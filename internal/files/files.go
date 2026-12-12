// Package files serves a node's filesystem over mesh service streams.
//
// Every message is a 4-byte big-endian length followed by JSON. A request is
// validated (and mutations are applied) before the overlay acknowledges it, so
// failures surface as ordinary service errors. After the acknowledgement:
//
//   - list:   server sends one Response with Entries.
//   - read:   server sends one Response with Name/Size, then exactly Size bytes.
//   - write:  client sends exactly Request.Size bytes, server replies Response.
//   - mkdir, rename, delete: server sends an empty Response.
package files

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ServiceName is the overlay service name of the file service.
const ServiceName = "files"

// Operations.
const (
	OpList   = "list"
	OpRead   = "read"
	OpWrite  = "write"
	OpMkdir  = "mkdir"
	OpRename = "rename"
	OpDelete = "delete"
)

const maxMessage = 16 << 20

// ErrDisabled is returned when the node does not allow remote file access.
var ErrDisabled = errors.New("remote file access is disabled on this node")

// Request is one file operation. Path may start with "~" for the home dir.
type Request struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	To   string `json:"to,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// Entry describes one directory entry.
type Entry struct {
	Name    string `json:"name"`
	Dir     bool   `json:"dir"`
	Link    bool   `json:"link,omitempty"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModUnix int64  `json:"modUnix"`
}

// Response is the server's reply.
type Response struct {
	Path    string  `json:"path,omitempty"`
	Parent  string  `json:"parent,omitempty"`
	Home    string  `json:"home,omitempty"`
	Name    string  `json:"name,omitempty"`
	Size    int64   `json:"size,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
	Error   string  `json:"error,omitempty"`
}

// Handler returns an overlay service handler for the local filesystem.
func Handler(enabled func() bool) func(context.Context, json.RawMessage) (func(net.Conn), error) {
	return func(_ context.Context, args json.RawMessage) (func(net.Conn), error) {
		if enabled != nil && !enabled() {
			return nil, ErrDisabled
		}
		var req Request
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, fmt.Errorf("files: invalid request: %w", err)
		}
		path, err := resolve(req.Path)
		if err != nil {
			return nil, err
		}
		switch req.Op {
		case OpList:
			resp, err := list(path)
			if err != nil {
				return nil, err
			}
			return reply(resp), nil
		case OpRead:
			return read(path)
		case OpWrite:
			return write(path, req.Size)
		case OpMkdir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return nil, err
			}
			return reply(Response{Path: path}), nil
		case OpRename:
			to, err := resolveTarget(path, req.To)
			if err != nil {
				return nil, err
			}
			if _, err := os.Lstat(to); err == nil {
				return nil, fmt.Errorf("%s already exists", filepath.Base(to))
			}
			if err := os.Rename(path, to); err != nil {
				return nil, err
			}
			return reply(Response{Path: to}), nil
		case OpDelete:
			if err := guardDelete(path); err != nil {
				return nil, err
			}
			if err := os.RemoveAll(path); err != nil {
				return nil, err
			}
			return reply(Response{Path: path}), nil
		default:
			return nil, fmt.Errorf("files: unsupported operation %q", req.Op)
		}
	}
}

func reply(resp Response) func(net.Conn) {
	return func(stream net.Conn) { _ = WriteMessage(stream, resp) }
}

func resolve(raw string) (string, error) {
	home, _ := os.UserHomeDir()
	p := strings.TrimSpace(raw)
	switch {
	case p == "" || p == "~":
		if home == "" {
			return "/", nil
		}
		return home, nil
	case strings.HasPrefix(p, "~/"):
		if home == "" {
			return "", errors.New("home directory is unknown")
		}
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path must be absolute: %s", raw)
	}
	return filepath.Clean(p), nil
}

// resolveTarget accepts a bare new name (same directory) or a full path.
func resolveTarget(from, to string) (string, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return "", errors.New("new name is required")
	}
	if !strings.ContainsRune(to, '/') && !strings.HasPrefix(to, "~") {
		if to == "." || to == ".." {
			return "", errors.New("invalid name")
		}
		return filepath.Join(filepath.Dir(from), to), nil
	}
	return resolve(to)
}

func guardDelete(path string) error {
	home, _ := os.UserHomeDir()
	if path == string(filepath.Separator) || path == filepath.VolumeName(path)+string(filepath.Separator) || (home != "" && path == filepath.Clean(home)) {
		return fmt.Errorf("refusing to delete %s", path)
	}
	return nil
}

func list(path string) (Response, error) {
	dirents, err := os.ReadDir(path)
	if err != nil {
		return Response{}, err
	}
	entries := make([]Entry, 0, len(dirents))
	for _, d := range dirents {
		info, err := d.Info()
		if err != nil {
			continue
		}
		entry := Entry{
			Name:    d.Name(),
			Dir:     info.IsDir(),
			Size:    info.Size(),
			Mode:    info.Mode().String(),
			ModUnix: info.ModTime().Unix(),
		}
		if info.Mode()&os.ModeSymlink != 0 {
			entry.Link = true
			if target, err := os.Stat(filepath.Join(path, d.Name())); err == nil {
				entry.Dir = target.IsDir()
				if !entry.Dir {
					entry.Size = target.Size()
				}
			}
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	home, _ := os.UserHomeDir()
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	return Response{Path: path, Parent: parent, Home: home, Entries: entries}, nil
}

func read(path string) (func(net.Conn), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is a directory", filepath.Base(path))
	}
	return func(stream net.Conn) {
		defer f.Close()
		if err := WriteMessage(stream, Response{Path: path, Name: info.Name(), Size: info.Size()}); err != nil {
			return
		}
		_, _ = io.CopyN(stream, f, info.Size())
	}, nil
}

func write(path string, size int64) (func(net.Conn), error) {
	if size < 0 {
		return nil, errors.New("upload size is required")
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", filepath.Base(path))
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".portrait-*")
	if err != nil {
		return nil, err
	}
	return func(stream net.Conn) {
		done := false
		defer func() {
			if !done {
				_ = tmp.Close()
				_ = os.Remove(tmp.Name())
			}
		}()
		if _, err := io.CopyN(tmp, stream, size); err != nil {
			_ = WriteMessage(stream, Response{Error: err.Error()})
			return
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
		_ = tmp.Chmod(mode)
		if err := tmp.Close(); err != nil {
			_ = WriteMessage(stream, Response{Error: err.Error()})
			return
		}
		if err := os.Rename(tmp.Name(), path); err != nil {
			_ = WriteMessage(stream, Response{Error: err.Error()})
			return
		}
		done = true
		_ = WriteMessage(stream, Response{Path: path, Name: filepath.Base(path), Size: size})
	}, nil
}

// WriteMessage writes one length-prefixed JSON message.
func WriteMessage(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	frame := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(frame, uint32(len(raw)))
	copy(frame[4:], raw)
	_, err = w.Write(frame)
	return err
}

// ReadResponse reads one Response and turns a reported error into an error.
func ReadResponse(r io.Reader) (Response, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Response{}, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size > maxMessage {
		return Response{}, errors.New("files: response too large")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Response{}, err
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
