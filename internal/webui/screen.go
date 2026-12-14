package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"portrait/internal/screen"
)

const (
	wsScreenVideo byte = 1
	wsScreenAudio byte = 2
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
	maxWidth, _ := strconv.Atoi(query.Get("maxWidth"))
	bitrate, _ := strconv.Atoi(query.Get("bitrate"))
	codec := query.Get("codec")
	accept := query.Get("accept")
	display := query.Get("display")
	windowID := query.Get("window")
	audio := query.Get("audio") == "1"

	upgrader := s.upgrader
	upgrader.CheckOrigin = sameOrigin
	upgrader.ReadBufferSize = 64 << 10
	upgrader.WriteBufferSize = 256 << 10
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	req := screen.Request{
		Codec:    codec,
		Accept:   accept,
		Display:  display,
		Window:   windowID,
		FPS:      fps,
		MaxWidth: maxWidth,
		Bitrate:  bitrate,
		Audio:    audio,
	}.Normalized()
	stream, err := s.ctrl.OpenScreen(ctx, nodeID, req)
	cancel()
	if err != nil {
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4000, truncate(err.Error(), 120)))
		return
	}
	defer stream.Close()

	go func() {
		defer conn.Close()
		var sendBuf []byte
		for {
			kind, payload, err := screen.ReadFrame(stream)
			if err != nil {
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "connection lost"))
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			switch kind {
			case screen.FrameVideo:
				if err := writeScreenBinaryBuf(conn, &sendBuf, wsScreenVideo, payload); err != nil {
					return
				}
			case screen.FrameAudio:
				if err := writeScreenBinaryBuf(conn, &sendBuf, wsScreenAudio, payload); err != nil {
					return
				}
			case screen.FrameClipboard:
				msg, _ := json.Marshal(map[string]any{"type": "clipboard", "clipboard": json.RawMessage(payload)})
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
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
			Text string `json:"text"`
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
		case "clipboard":
			payload, err := json.Marshal(screen.ClipboardText{Text: envelope.Text})
			if err != nil {
				return
			}
			if err := screen.WriteFrame(stream, screen.FrameClipboard, payload); err != nil {
				return
			}
		}
	}
}

func writeScreenBinaryBuf(conn *websocket.Conn, buf *[]byte, tag byte, payload []byte) error {
	need := 1 + len(payload)
	if cap(*buf) < need {
		*buf = make([]byte, need)
	} else {
		*buf = (*buf)[:need]
	}
	frame := *buf
	frame[0] = tag
	copy(frame[1:], payload)
	return conn.WriteMessage(websocket.BinaryMessage, frame)
}

func (s *Server) screenControl(w http.ResponseWriter, r *http.Request, req screen.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	stream, err := s.ctrl.OpenScreen(ctx, r.PathValue("id"), req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": strings.TrimPrefix(err.Error(), "overlay: ")})
		return
	}
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(15 * time.Second))
	kind, payload, err := screen.ReadFrame(stream)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if kind == screen.FrameError {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": string(payload)})
		return
	}
	// Older Portrait nodes ignore req.Op and immediately reply with a stream Info
	// frame (which carries "backend" instead of "apps"/"windows"). Detect that
	// cleanly instead of returning misleading empty lists.
	if isLegacyStreamInfo(req.Op, payload) {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "node needs an updated Portrait version",
			"code":  "unsupported",
		})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func isLegacyStreamInfo(op string, payload []byte) bool {
	var probe map[string]json.RawMessage
	if json.Unmarshal(payload, &probe) != nil {
		return false
	}
	_, hasBackend := probe["backend"]
	if !hasBackend {
		return false
	}
	switch op {
	case screen.OpListApps:
		_, ok := probe["apps"]
		return !ok
	case screen.OpListWindows:
		_, ok := probe["windows"]
		return !ok
	case screen.OpLaunchApp:
		_, ok := probe["ok"]
		return !ok
	case screen.OpPermissions, screen.OpRequestPerm:
		_, ok := probe["screenRecording"]
		return !ok
	}
	return false
}

func (s *Server) handleScreenWindows(w http.ResponseWriter, r *http.Request) {
	s.screenControl(w, r, screen.Request{Op: screen.OpListWindows})
}

func (s *Server) handleScreenApps(w http.ResponseWriter, r *http.Request) {
	s.screenControl(w, r, screen.Request{Op: screen.OpListApps})
}

func (s *Server) handleScreenAppIcon(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := screen.Request{
		Op:      screen.OpAppIcon,
		AppID:   q.Get("id"),
		AppPath: q.Get("path"),
		AppIcon: q.Get("icon"),
	}
	if req.AppID == "" && req.AppPath == "" && req.AppIcon == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	stream, err := s.ctrl.OpenScreen(ctx, r.PathValue("id"), req)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, payload, err := screen.ReadFrame(stream)
	if err != nil || kind != screen.FrameIcon {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	nl := bytes.IndexByte(payload, '\n')
	if nl <= 0 || nl+1 >= len(payload) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	contentType := string(payload[:nl])
	imgBytes := payload[nl+1:]
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(imgBytes)))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(imgBytes)
}

func (s *Server) handleScreenLaunch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AppID   string `json:"appId"`
		AppPath string `json:"appPath"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	s.screenControl(w, r, screen.Request{
		Op:      screen.OpLaunchApp,
		AppID:   body.AppID,
		AppPath: body.AppPath,
	})
}

func (s *Server) handleScreenPermissions(w http.ResponseWriter, r *http.Request) {
	s.screenControl(w, r, screen.Request{Op: screen.OpPermissions})
}

func (s *Server) handleScreenRequestPermission(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Permission string `json:"permission"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	s.screenControl(w, r, screen.Request{
		Op:         screen.OpRequestPerm,
		Permission: body.Permission,
	})
}
