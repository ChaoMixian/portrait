package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/websocket"

	"portrait/internal/screen"
)

// handleWSScreen streams live remote desktop frames over the mesh overlay and
// forwards mouse/keyboard input back to the target machine.
func (s *Server) handleWSScreen(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin screen request"})
		return
	}
	query := r.URL.Query()
	nodeID := query.Get("node")
	if nodeID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node is required"})
		return
	}
	fps, _ := strconv.Atoi(query.Get("fps"))
	quality, _ := strconv.Atoi(query.Get("quality"))
	maxWidth, _ := strconv.Atoi(query.Get("maxWidth"))

	upgrader := s.upgrader
	upgrader.CheckOrigin = sameOrigin
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	stream, err := s.ctrl.OpenScreen(ctx, nodeID, screen.Request{
		FPS:      fps,
		Quality:  quality,
		MaxWidth: maxWidth,
	}.Normalized())
	cancel()
	if err != nil {
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4000, truncate(err.Error(), 120)))
		return
	}
	defer stream.Close()

	go func() {
		defer conn.Close()
		for {
			kind, payload, err := screen.ReadFrame(stream)
			if err != nil {
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "connection lost"))
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			switch kind {
			case screen.FrameJPEG:
				if err := conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
					return
				}
			case screen.FrameInfo:
				msg, _ := json.Marshal(map[string]any{"type": "info", "info": json.RawMessage(payload)})
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			case screen.FrameError:
				msg, _ := json.Marshal(map[string]any{"type": "error", "error": string(payload)})
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			}
		}
	}()

	conn.SetReadLimit(256 << 10)
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		var envelope struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			continue
		}
		switch envelope.Kind {
		case "config":
			if err := screen.WriteFrame(stream, screen.FrameConfig, data); err != nil {
				return
			}
		case "input":
			if err := screen.WriteFrame(stream, screen.FrameInput, data); err != nil {
				return
			}
		}
	}
}
