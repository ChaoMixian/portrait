package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gorilla/websocket"

	"portrait/internal/term"
)

// sameOrigin rejects cross-site WebSocket handshakes. Browsers always send
// Origin on WebSocket upgrades; a shell endpoint must only accept our own UI.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// handleWSTerm bridges a browser terminal to a shell on any mesh node.
// Binary messages from the client are keystrokes; text messages are JSON
// control frames ({"type":"resize","cols":N,"rows":N} or {"type":"eof"}).
// Shell output is sent back as binary messages. With pipe=1 the command runs
// without a terminal and every output message starts with a stream byte:
// 1 for stdout, 2 for stderr.
func (s *Server) handleWSTerm(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin terminal request"})
		return
	}
	query := r.URL.Query()
	nodeID := query.Get("node")
	if nodeID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node is required"})
		return
	}
	pipe := query.Get("pipe") == "1"
	cols, _ := strconv.Atoi(query.Get("cols"))
	rows, _ := strconv.Atoi(query.Get("rows"))
	upgrader := s.upgrader
	upgrader.CheckOrigin = sameOrigin
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	shell, err := s.ctrl.OpenTerminal(ctx, nodeID, term.Request{
		Cols:    clampDim(cols, 80),
		Rows:    clampDim(rows, 24),
		Command: query.Get("cmd"),
		Pipe:    pipe,
	})
	cancel()
	if err != nil {
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4000, truncate(err.Error(), 120)))
		return
	}
	defer shell.Close()

	go func() {
		defer conn.Close()
		buf := make([]byte, term.MaxFrame+1)
		for {
			chunk, isErr, err := term.ReadOutput(shell, buf[1:])
			if len(chunk) > 0 {
				msg := chunk
				if pipe {
					buf[0] = 1
					if isErr {
						buf[0] = 2
					}
					msg = buf[:len(chunk)+1]
				}
				_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
				if werr := conn.WriteMessage(websocket.BinaryMessage, msg); werr != nil {
					return
				}
			}
			if err != nil {
				var exited term.ErrExited
				if errors.As(err, &exited) {
					_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, fmt.Sprintf("exited %d", exited.Code)))
				} else {
					// The mesh stream dropped (peer restarted, path changed);
					// the client reconnects on this code.
					_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "connection lost"))
				}
				return
			}
		}
	}()

	conn.SetReadLimit(1 << 20)
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		switch kind {
		case websocket.BinaryMessage:
			if err := term.WriteInput(shell, data); err != nil {
				return
			}
		case websocket.TextMessage:
			var msg struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "eof" {
				if err := term.WriteEOF(shell); err != nil {
					return
				}
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "resize" {
				if err := term.WriteResize(shell, clampDim(msg.Cols, 80), clampDim(msg.Rows, 24)); err != nil {
					return
				}
			}
		}
	}
}

func clampDim(v, def int) uint16 {
	if v <= 0 {
		return uint16(def)
	}
	if v > 1000 {
		return 1000
	}
	return uint16(v)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
