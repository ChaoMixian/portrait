package webui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"portrait/internal/files"
)

const maxUploadBytes = 8 << 30

func (s *Server) dialFiles(r *http.Request, req files.Request) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	return s.ctrl.OpenFiles(ctx, r.PathValue("id"), req)
}

func filesError(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": strings.TrimPrefix(err.Error(), "overlay: ")})
}

// fileListResponse always carries an entries array: the UI treats a listing
// without one as a malformed response.
type fileListResponse struct {
	Path    string        `json:"path,omitempty"`
	Parent  string        `json:"parent,omitempty"`
	Home    string        `json:"home,omitempty"`
	Entries []files.Entry `json:"entries"`
}

func (s *Server) handleFilesList(w http.ResponseWriter, r *http.Request) {
	conn, err := s.dialFiles(r, files.Request{Op: files.OpList, Path: r.URL.Query().Get("path")})
	if err != nil {
		filesError(w, err)
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	resp, err := files.ReadResponse(conn)
	if err != nil {
		filesError(w, err)
		return
	}
	if resp.Entries == nil {
		resp.Entries = []files.Entry{}
	}
	writeJSON(w, http.StatusOK, fileListResponse{
		Path:    resp.Path,
		Parent:  resp.Parent,
		Home:    resp.Home,
		Entries: resp.Entries,
	})
}

func (s *Server) handleFilesDownload(w http.ResponseWriter, r *http.Request) {
	conn, err := s.dialFiles(r, files.Request{Op: files.OpRead, Path: r.URL.Query().Get("path")})
	if err != nil {
		filesError(w, err)
		return
	}
	defer conn.Close()
	resp, err := files.ReadResponse(conn)
	if err != nil {
		filesError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(resp.Size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": resp.Name}))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.CopyN(w, conn, resp.Size)
}

// handleFilesContent serves a remote file inline with a detected MIME type so
// the workspace's native preview and editor windows can render or edit it.
func (s *Server) handleFilesContent(w http.ResponseWriter, r *http.Request) {
	conn, err := s.dialFiles(r, files.Request{Op: files.OpRead, Path: r.URL.Query().Get("path")})
	if err != nil {
		filesError(w, err)
		return
	}
	defer conn.Close()
	resp, err := files.ReadResponse(conn)
	if err != nil {
		filesError(w, err)
		return
	}
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(resp.Name)))
	var head []byte
	if contentType == "" && resp.Size > 0 {
		n := min(resp.Size, 512)
		head = make([]byte, n)
		readN, _ := io.ReadFull(conn, head)
		head = head[:readN]
		contentType = http.DetectContentType(head)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(resp.Size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": resp.Name}))
	w.Header().Set("Cache-Control", "no-store")
	if len(head) > 0 {
		_, _ = io.Copy(w, bytes.NewReader(head))
		_, _ = io.CopyN(w, conn, resp.Size-int64(len(head)))
		return
	}
	_, _ = io.CopyN(w, conn, resp.Size)
}
func (s *Server) handleFilesUpload(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if r.ContentLength < 0 {
		writeJSON(w, http.StatusLengthRequired, map[string]string{"error": "Content-Length is required"})
		return
	}
	if r.ContentLength > maxUploadBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "file is too large"})
		return
	}
	conn, err := s.dialFiles(r, files.Request{Op: files.OpWrite, Path: path, Size: r.ContentLength})
	if err != nil {
		filesError(w, err)
		return
	}
	defer conn.Close()
	if _, err := io.CopyN(conn, r.Body, r.ContentLength); err != nil {
		filesError(w, fmt.Errorf("upload interrupted: %w", err))
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	resp, err := files.ReadResponse(conn)
	if err != nil {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFilesOp(w http.ResponseWriter, r *http.Request) {
	var req files.Request
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	switch req.Op {
	case files.OpMkdir, files.OpRename, files.OpDelete:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported operation"})
		return
	}
	req.Size = 0
	conn, err := s.dialFiles(r, req)
	if err != nil {
		filesError(w, err)
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	resp, err := files.ReadResponse(conn)
	if err != nil && !errors.Is(err, io.EOF) {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
