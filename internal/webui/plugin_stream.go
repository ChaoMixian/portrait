package webui

import (
	"github.com/gorilla/websocket"
	"net/http"
	"time"
)

func (s *Server) handlePluginStream(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-origin stream", 403)
		return
	}
	ctrl, ok := s.ctrl.(pluginController)
	if !ok || ctrl.Plugins() == nil {
		http.Error(w, "plugins unavailable", 503)
		return
	}
	m := ctrl.Plugins()
	if digest := r.URL.Query().Get("digest"); digest != "" {
		if _, err := m.PagePackage(digest, "resources:invoke"); err != nil {
			http.Error(w, err.Error(), 403)
			return
		}
	}
	stream, err := m.OpenStream(r.Context(), r.URL.Query().Get("resource"), r.URL.Query().Get("channel"))
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	defer stream.Close()
	upgrader := s.upgrader
	upgrader.CheckOrigin = sameOrigin
	socket, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer socket.Close()
	socket.SetReadLimit(1 << 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer socket.Close()
		defer stream.Close()
		buffer := make([]byte, 32768)
		for {
			n, err := stream.Read(buffer)
			if n > 0 {
				socket.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if socket.WriteMessage(websocket.BinaryMessage, buffer[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		kind, b, err := socket.ReadMessage()
		if err != nil {
			break
		}
		if kind != websocket.BinaryMessage {
			continue
		}
		stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err = stream.Write(b); err != nil {
			break
		}
	}
	stream.Close()
	socket.Close()
	<-done
}
