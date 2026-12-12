package files

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func call(t *testing.T, req Request, body []byte) (Response, []byte, error) {
	t.Helper()
	args, _ := json.Marshal(req)
	session, err := Handler(nil)(context.Background(), args)
	if err != nil {
		return Response{}, nil, err
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		session(server)
	}()
	defer client.Close()
	if body != nil {
		go func() { _, _ = client.Write(body) }()
	}
	resp, err := ReadResponse(client)
	if err != nil {
		return resp, nil, err
	}
	var data []byte
	if req.Op == OpRead {
		data, err = io.ReadAll(io.LimitReader(client, resp.Size))
	}
	return resp, data, err
}

func TestFileOperations(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := call(t, Request{Op: OpMkdir, Path: filepath.Join(dir, "sub")}, nil); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload := bytes.Repeat([]byte("portrait"), 4096)
	target := filepath.Join(dir, "sub", "a.txt")
	if _, _, err := call(t, Request{Op: OpWrite, Path: target, Size: int64(len(payload))}, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp, data, err := call(t, Request{Op: OpRead, Path: target}, nil)
	if err != nil || !bytes.Equal(data, payload) || resp.Name != "a.txt" {
		t.Fatalf("read: err=%v name=%q equal=%v", err, resp.Name, bytes.Equal(data, payload))
	}
	if _, _, err := call(t, Request{Op: OpRename, Path: target, To: "b.txt"}, nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	resp, _, err = call(t, Request{Op: OpList, Path: filepath.Join(dir, "sub")}, nil)
	if err != nil || len(resp.Entries) != 1 || resp.Entries[0].Name != "b.txt" || resp.Entries[0].Size != int64(len(payload)) {
		t.Fatalf("list: err=%v entries=%+v", err, resp.Entries)
	}
	resp, _, err = call(t, Request{Op: OpList, Path: dir}, nil)
	if err != nil || len(resp.Entries) != 1 || !resp.Entries[0].Dir {
		t.Fatalf("dirs first: %+v", resp.Entries)
	}
	if _, _, err := call(t, Request{Op: OpDelete, Path: filepath.Join(dir, "sub")}, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); !os.IsNotExist(err) {
		t.Fatal("delete should remove the directory")
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".*portrait-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestFileGuards(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, req := range []Request{
		{Op: OpDelete, Path: "/"},
		{Op: OpDelete, Path: "~"},
		{Op: OpList, Path: "relative/path"},
		{Op: OpRename, Path: home, To: ".."},
		{Op: "chmod", Path: "/tmp"},
	} {
		if _, _, err := call(t, req, nil); err == nil {
			t.Fatalf("%+v should be rejected", req)
		}
	}
	if _, err := Handler(func() bool { return false })(context.Background(), []byte(`{"op":"list"}`)); err != ErrDisabled {
		t.Fatalf("disabled err = %v", err)
	}
}
