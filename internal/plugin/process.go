package plugin

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"portrait/internal/topology"
)

type runner struct {
	stopping        bool
	previous        *activation
	executionConfig json.RawMessage
	manager         *Manager
	deployment      topology.PluginDeployment
	pkg             Package
	node            string
	token           string
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	mu              sync.RWMutex
	status          Instance
	address         string
	client          *http.Client
}

func newRunner(m *Manager, d topology.PluginDeployment, p Package, node string) *runner {
	ctx, cancel := context.WithCancel(m.ctx)
	return &runner{previous: m.previous(node, p.Manifest.ID, d.Digest), executionConfig: d.Config, manager: m, deployment: d, pkg: p, node: node, token: randomToken(), ctx: ctx, cancel: cancel, done: make(chan struct{}), client: &http.Client{Transport: &http.Transport{Proxy: nil}}, status: Instance{Plugin: d.ID, Node: node, Digest: p.Digest, DesiredDigest: d.Digest, RolledBack: p.Digest != d.Digest, State: "starting"}}
}
func (r *runner) stop() {
	r.mu.Lock()
	r.stopping = true
	address := r.address
	r.mu.Unlock()
	if address != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var reply any
		_ = r.call(ctx, "/shutdown", map[string]bool{}, &reply)
		cancel()
		select {
		case <-r.done:
		case <-time.After(2 * time.Second):
		}
	}
	r.cancel()
	<-r.done
	r.client.CloseIdleConnections()
}
func (r *runner) state(state, why string) {
	r.mu.Lock()
	r.status.State = state
	r.status.Error = why
	r.mu.Unlock()
}
func (r *runner) log(line string) {
	if len(line) > 2000 {
		line = line[:2000]
	}
	line = strings.ReplaceAll(line, r.token, "[redacted]")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Logs = append(r.status.Logs, line)
	if len(r.status.Logs) > 100 {
		r.status.Logs = r.status.Logs[len(r.status.Logs)-100:]
	}
}

var bunExtractMu sync.Mutex

func resolveBun(configured, dataDir string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if p := os.Getenv("PORTRAIT_BUN"); p != "" {
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	name := "bun"
	if filepath.Ext(exe) == ".exe" {
		name = "bun.exe"
	}
	roots := []string{
		filepath.Join(filepath.Dir(exe), "runtime"),
		filepath.Join(filepath.Dir(exe), "..", "lib", "portrait", "runtime"),
		filepath.Join(filepath.Dir(exe), "..", "Resources", "runtime"),
	}
	candidates := make([]string, 0, len(roots))
	for _, root := range roots {
		candidates = append(candidates, filepath.Join(root, name))
	}
	for _, p := range candidates {
		if st, e := os.Stat(p); e == nil && !st.IsDir() {
			return p, nil
		}
	}
	for _, root := range roots {
		archive := filepath.Join(root, "bun-runtime.zip")
		checksum := filepath.Join(root, "bun-runtime.sha256")
		if _, e := os.Stat(archive); e == nil {
			return extractBunArchive(archive, checksum, dataDir, name)
		}
	}
	return "", errors.New("bundled Bun unavailable; set PORTRAIT_BUN for development")
}

func extractBunArchive(archivePath, checksumPath, dataDir, executableName string) (string, error) {
	bunExtractMu.Lock()
	defer bunExtractMu.Unlock()
	rawChecksum, err := os.ReadFile(checksumPath)
	if err != nil {
		return "", fmt.Errorf("read Bun checksum: %w", err)
	}
	fields := strings.Fields(string(rawChecksum))
	if len(fields) == 0 {
		return "", errors.New("empty Bun checksum")
	}
	expected := strings.ToLower(fields[0])
	if len(expected) != sha256.Size*2 {
		return "", errors.New("invalid Bun checksum")
	}
	archive, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, archive); err != nil {
		archive.Close()
		return "", err
	}
	archive.Close()
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		return "", errors.New("compressed Bun checksum mismatch")
	}
	targetDir := filepath.Join(dataDir, "runtime", "bun-"+expected[:16])
	target := filepath.Join(targetDir, executableName)
	if st, e := os.Stat(target); e == nil && !st.IsDir() {
		return target, nil
	}
	if err = os.MkdirAll(targetDir, 0700); err != nil {
		return "", err
	}
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	var member *zip.File
	for _, file := range reader.File {
		if pathBase := filepath.Base(filepath.Clean(file.Name)); pathBase == executableName {
			if member != nil {
				return "", errors.New("Bun archive contains multiple executables")
			}
			member = file
		}
	}
	if member == nil {
		return "", errors.New("Bun executable missing from archive")
	}
	source, err := member.Open()
	if err != nil {
		return "", err
	}
	defer source.Close()
	temp, err := os.CreateTemp(targetDir, ".bun-")
	if err != nil {
		return "", err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	written, err := io.Copy(temp, io.LimitReader(source, 256<<20))
	if err != nil {
		temp.Close()
		return "", err
	}
	if written == 256<<20 {
		temp.Close()
		return "", errors.New("Bun executable exceeds size limit")
	}
	if err = temp.Chmod(0700); err != nil {
		temp.Close()
		return "", err
	}
	if err = temp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tempPath, target); err != nil {
		if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() {
			return target, nil
		}
		return "", err
	}
	return target, nil
}
func (r *runner) run() {
	defer close(r.done)
	defer func() { r.mu.Lock(); r.address = ""; r.mu.Unlock() }()
	if !r.pkg.Manifest.Supported() {
		r.state("unsupported", "this operating system or architecture is not supported")
		return
	}
	if r.pkg.Manifest.Entry == "" {
		r.state("active", "")
		<-r.ctx.Done()
		return
	}
	bun, err := resolveBun(r.manager.opts.Bun, r.manager.opts.DataDir)
	if err != nil {
		r.state("unavailable", err.Error())
		return
	}
	checkCtx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	version, err := exec.CommandContext(checkCtx, bun, "--version").Output()
	cancel()
	if err != nil || strings.TrimSpace(string(version)) != "1.4.5" {
		r.state("unavailable", "Bun 1.4.5 is required")
		return
	}
	for attempt := 0; attempt < 6; attempt++ {
		if r.ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		r.status.Restarts = attempt
		r.mu.Unlock()
		started := time.Now()
		err = r.execute(bun)
		r.mu.RLock()
		stopping := r.stopping
		r.mu.RUnlock()
		if r.ctx.Err() != nil || stopping {
			return
		}
		why := "plugin exited"
		if err != nil {
			why = err.Error()
		}
		if r.previous != nil && r.pkg.Digest == r.deployment.Digest && time.Since(started) < 10*time.Second {
			r.state("failed", why)
			return
		}
		r.state("backoff", why)
		if time.Since(started) > time.Minute {
			attempt = 0
		}
		delay := time.Second * time.Duration(1<<attempt)
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(delay):
		}
	}
	r.state("failed", "restart budget exhausted; disable and enable the deployment to retry")
}
func (r *runner) execute(bun string) error {
	r.state("starting", "")
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, "run", filepath.Join(r.pkg.Root, filepath.FromSlash(r.pkg.Manifest.Entry)))
	cmd.Dir = r.pkg.Root
	data := filepath.Join(r.manager.opts.DataDir, "plugins", "data", r.node, r.pkg.Manifest.ID)
	if err := os.MkdirAll(data, 0700); err != nil {
		return err
	}
	// Do not copy the node's environment (which may carry service credentials).
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SystemRoot", "TEMP", "TMP", "TMPDIR", "LANG"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	config, err := r.pkg.Manifest.ComposeConfig(r.executionConfig)
	if err != nil {
		return err
	}
	if len(config) == 0 {
		config = json.RawMessage("{}")
	}
	cmd.Env = append(cmd.Env, "PORTRAIT_PLUGIN_TOKEN="+r.token, "PORTRAIT_NODE_ID="+r.node, "PORTRAIT_PLUGIN_ID="+r.pkg.Manifest.ID, "PORTRAIT_PLUGIN_CONFIG="+string(config), "PORTRAIT_PLUGIN_DATA="+data, "PORTRAIT_HOST_URL=http://"+r.manager.listener.Addr().String())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	configureProcess(cmd)
	cmd.WaitDelay = 2 * time.Second
	if err = cmd.Start(); err != nil {
		return err
	}
	if err := trackProcess(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	defer terminateProcess(cmd)
	ready := make(chan string, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), 65536)
		for scanner.Scan() {
			var msg struct {
				Portrait int `json:"portrait"`
				Port     int `json:"port"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) == nil && msg.Portrait == Protocol && msg.Port > 0 && msg.Port < 65536 {
				select {
				case ready <- "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(msg.Port)):
				default:
				}
			} else {
				r.log(scanner.Text())
			}
		}
	}()
	go func() {
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), 65536)
		for scanner.Scan() {
			r.log(scanner.Text())
		}
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() { r.mu.Lock(); r.address = ""; r.mu.Unlock() }()
	select {
	case address := <-ready:
		r.mu.Lock()
		r.address = address
		r.mu.Unlock()
		r.state("active", "")
	case err := <-exited:
		return err
	case <-ctx.Done():
		requestStop(cmd)
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			terminateProcess(cmd)
			<-exited
		}
		return ctx.Err()
	case <-time.After(10 * time.Second):
		cancel()
		terminateProcess(cmd)
		<-exited
		return errors.New("plugin readiness timed out")
	}
	remembered := false
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			return err
		case <-ctx.Done():
			requestStop(cmd)
			select {
			case <-exited:
			case <-time.After(2 * time.Second):
				terminateProcess(cmd)
				<-exited
			}
			return ctx.Err()
		case <-tick.C:
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			var health struct {
				OK bool `json:"ok"`
			}
			err := r.call(cctx, "/health", nil, &health)
			cancel()
			if err != nil || !health.OK {
				terminateProcess(cmd)
				<-exited
				return errors.New("plugin health check failed")
			}
			if !remembered {
				r.remember()
				remembered = true
			}
		}
	}
}
func (r *runner) call(ctx context.Context, path string, input, output any) error {
	r.mu.RLock()
	address := r.address
	r.mu.RUnlock()
	if address == "" {
		return errors.New("plugin unavailable")
	}
	var body io.Reader
	method := "GET"
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, address+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("plugin returned HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(output)
}
func (r *runner) snapshot(ctx context.Context) (Instance, []Resource) {
	r.mu.RLock()
	status := r.status
	status.Logs = slices.Clone(status.Logs)
	r.mu.RUnlock()
	out := []Resource{}
	if status.State != "active" || r.pkg.Manifest.Entry == "" {
		return status, out
	}
	var resources []Resource
	cctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := r.call(cctx, "/resources", nil, &resources); err != nil {
		status.Error = err.Error()
		status.State = "unavailable"
		return status, out
	}
	if len(resources) > 1024 {
		status.Error = "plugin resource limit exceeded"
		return status, out
	}
	now := time.Now().UnixMilli()
	for _, v := range resources {
		if !validID.MatchString(v.Key) || !slices.Contains(r.pkg.Manifest.ResourceTypes, v.Type) || len(v.Value) > 65536 {
			continue
		}
		v.ID = resourceID(r.pkg.Manifest.ID, r.node, v.Key)
		v.Node = r.node
		v.Plugin = r.pkg.Manifest.ID
		v.ObservedAt = now
		v.Stale = v.UpdatedAt <= 0 || v.UpdatedAt > now+1000 || now-v.UpdatedAt > 15000
		out = append(out, v)
	}
	return status, out
}
