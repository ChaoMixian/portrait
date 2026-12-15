//go:build windows

package term

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole = kernel32.NewProc("ResizePseudoConsole")
	procUpdateProcAttribute = kernel32.NewProc("UpdateProcThreadAttribute")
)

// shellCommand runs command through cmd.exe; pipe mode works on all Windows
// versions.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd.exe", "/C", command)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

type windowsShell struct {
	path       string
	powershell bool
}

// findWindowsShell picks the interactive shell. pwsh is preferred over the
// built-in Windows PowerShell, with cmd.exe as the last resort.
func findWindowsShell() (windowsShell, error) {
	candidates := []string{"pwsh.exe", "powershell.exe"}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		candidates = append(candidates, comspec)
	}
	candidates = append(candidates, "cmd.exe")
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		name := strings.ToLower(filepath.Base(path))
		powershell := name == "pwsh.exe" || name == "powershell.exe"
		return windowsShell{path: path, powershell: powershell}, nil
	}
	return windowsShell{}, errors.New("term: no Windows shell found")
}

func (s windowsShell) argv(command string) []string {
	if s.powershell {
		if command == "" {
			return []string{s.path, "-NoLogo"}
		}
		return []string{s.path, "-NoLogo", "-Command", command}
	}
	if command == "" {
		return []string{s.path}
	}
	return []string{s.path, "/C", command}
}

type conPTY struct {
	console    windows.Handle
	consoleIn  windows.Handle
	consoleOut windows.Handle
	process    windows.Handle
	stdin      *os.File
	stdout     *os.File
	reader     *outputReader

	exited   chan struct{}
	exitCode int

	mu            sync.Mutex
	consoleClosed bool

	closeOnce   sync.Once
	processOnce sync.Once
}

func startPTY(req Request) (*session, error) {
	if err := checkConPTY(); err != nil {
		return nil, err
	}
	shell, err := findWindowsShell()
	if err != nil {
		return nil, err
	}
	p, err := startConPTY(shell.argv(req.Command), conPTYSize(req.Cols, req.Rows))
	if err != nil {
		return nil, err
	}
	return &session{
		stdin:   p.stdin,
		stdout:  p.reader,
		eof:     func() { _, _ = p.stdin.Write([]byte{0x1a, '\r'}) },
		closeIO: p.close,
		resize: func(cols, rows uint16) error {
			return p.resize(conPTYSize(cols, rows))
		},
		wait: p.wait,
	}, nil
}

func checkConPTY() error {
	version := windows.RtlGetVersion()
	if version.MajorVersion < 10 || (version.MajorVersion == 10 && version.BuildNumber < 17763) {
		return errors.New("term: interactive terminals require Windows 10 version 1809 or later")
	}
	if err := procCreatePseudoConsole.Find(); err != nil {
		return errors.New("term: ConPTY is not available on this Windows installation")
	}
	if err := procResizePseudoConsole.Find(); err != nil {
		return errors.New("term: ConPTY resizing is not available on this Windows installation")
	}
	if err := procUpdateProcAttribute.Find(); err != nil {
		return errors.New("term: ConPTY process attributes are not available on this Windows installation")
	}
	return nil
}

func startConPTY(argv []string, size windows.Coord) (*conPTY, error) {
	var inRead, inWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("term: create console input: %w", err)
	}
	var outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, fmt.Errorf("term: create console output: %w", err)
	}

	var console windows.Handle
	if err := windows.CreatePseudoConsole(size, inRead, outWrite, 0, &console); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("term: create pseudo console: %w", err)
	}
	process, err := startConPTYProcess(console, argv)
	if err != nil {
		windows.ClosePseudoConsole(console)
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(outWrite)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}

	// The console-side pipe ends must stay open for the console's lifetime.
	// Closing them right after CreatePseudoConsole starts the shell but
	// leaves its output pipe empty.
	stdout := os.NewFile(uintptr(outRead), "conpty-out")
	p := &conPTY{
		console:    console,
		consoleIn:  inRead,
		consoleOut: outWrite,
		process:    process,
		stdin:      os.NewFile(uintptr(inWrite), "conpty-in"),
		stdout:     stdout,
		reader:     newOutputReader(stdout),
		exited:     make(chan struct{}),
	}
	go p.awaitExit()
	return p, nil
}

func startConPTYProcess(console windows.Handle, argv []string) (windows.Handle, error) {
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, fmt.Errorf("term: prepare pseudo console attributes: %w", err)
	}
	defer attributes.Delete()
	attributeList := attributes.List()
	// PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE takes the HPCON value itself.
	ok, _, attributeErr := procUpdateProcAttribute.Call(
		uintptr(unsafe.Pointer(attributeList)),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(console),
		unsafe.Sizeof(console),
		0,
		0,
	)
	if ok == 0 {
		return 0, fmt.Errorf("term: attach pseudo console: %w", attributeErr)
	}

	startup := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:    uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags: windows.STARTF_USESTDHANDLES,
		},
		ProcThreadAttributeList: attributeList,
	}
	program, err := windows.UTF16PtrFromString(argv[0])
	if err != nil {
		return 0, fmt.Errorf("term: encode shell path: %w", err)
	}
	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return 0, fmt.Errorf("term: encode shell command: %w", err)
	}
	env := windowsEnvironment("TERM=xterm-256color", "COLORTERM=truecolor")
	var dir *uint16
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dir, _ = windows.UTF16PtrFromString(home)
	}

	var process windows.ProcessInformation
	err = windows.CreateProcess(
		program,
		commandLine,
		nil,
		nil,
		false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&env[0],
		dir,
		&startup.StartupInfo,
		&process,
	)
	if err != nil {
		return 0, fmt.Errorf("term: start shell: %w", err)
	}
	_ = windows.CloseHandle(process.Thread)
	return process.Process, nil
}

func windowsEnvironment(extra ...string) []uint16 {
	env := os.Environ()
	index := make(map[string]int, len(env))
	for i, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		index[strings.ToUpper(key)] = i
	}
	for _, entry := range extra {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		if i, ok := index[upper]; ok {
			env[i] = entry
		} else {
			index[upper] = len(env)
			env = append(env, entry)
		}
	}
	slices.SortFunc(env, func(a, b string) int {
		ak, _, _ := strings.Cut(a, "=")
		bk, _, _ := strings.Cut(b, "=")
		if cmp := strings.Compare(strings.ToUpper(ak), strings.ToUpper(bk)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a, b)
	})

	block := make([]uint16, 0, len(env)*8)
	for _, entry := range env {
		for _, r := range entry {
			block = utf16.AppendRune(block, r)
		}
		block = append(block, 0)
	}
	return append(block, 0)
}

func conPTYSize(cols, rows uint16) windows.Coord {
	return windows.Coord{
		X: int16(min(max(orDefault(cols, 80), 1), 32767)),
		Y: int16(min(max(orDefault(rows, 24), 1), 32767)),
	}
}

func (p *conPTY) awaitExit() {
	_, _ = windows.WaitForSingleObject(p.process, windows.INFINITE)
	var code uint32
	if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
		code = 1
	}
	p.exitCode = int(int32(code))
	close(p.exited)

	// ConPTY's output pipe can stay open after the shell exits. Drain it
	// before closing the console, which then ends the stream.
	p.reader.touch()
	p.drainOutput()
	p.closeConsole()
}

func (p *conPTY) drainOutput() {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if p.reader.idle() >= 150*time.Millisecond {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type outputReader struct {
	r    io.Reader
	last atomic.Int64
}

func newOutputReader(r io.Reader) *outputReader {
	reader := &outputReader{r: r}
	reader.touch()
	return reader
}

func (r *outputReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.touch()
	}
	return n, err
}

func (r *outputReader) touch() {
	r.last.Store(time.Now().UnixNano())
}

func (r *outputReader) idle() time.Duration {
	return time.Since(time.Unix(0, r.last.Load()))
}

func (p *conPTY) wait() int {
	select {
	case <-p.exited:
	default:
		_ = windows.TerminateProcess(p.process, 1)
		<-p.exited
	}
	return p.exitCode
}

func (p *conPTY) resize(size windows.Coord) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.consoleClosed {
		return errors.New("term: pseudo console is closed")
	}
	return windows.ResizePseudoConsole(p.console, size)
}

func (p *conPTY) closeConsole() {
	p.mu.Lock()
	if p.consoleClosed {
		p.mu.Unlock()
		return
	}
	p.consoleClosed = true
	console := p.console
	p.mu.Unlock()

	go func() {
		windows.ClosePseudoConsole(console)
		_ = windows.CloseHandle(p.consoleIn)
		_ = windows.CloseHandle(p.consoleOut)
		_ = p.stdout.Close()
	}()
}

func (p *conPTY) close() {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		p.closeConsole()
		p.processOnce.Do(func() {
			_ = windows.CloseHandle(p.process)
		})
	})
}

func orDefault(v, def uint16) uint16 {
	if v == 0 {
		return def
	}
	return v
}
