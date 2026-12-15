//go:build (linux) && !android && !ios

package screen

import (
	"os"
	"sync"
	"time"

	"portrait/internal/screen/wayland"
)

// waylandSession keeps one long-lived compositor connection so window
// lists are in-memory snapshots kept current by compositor events rather
// than a query per call.
var waylandSession struct {
	mu       sync.Mutex
	desk     *wayland.Desktop
	failedAt time.Time
}

// waylandDesktop returns the shared connection, or nil when the session is
// not Wayland or the compositor lacks ext-foreign-toplevel-list.
func waylandDesktop() *wayland.Desktop {
	waylandSession.mu.Lock()
	defer waylandSession.mu.Unlock()
	if d := waylandSession.desk; d != nil {
		select {
		case <-d.Done():
			waylandSession.desk = nil
		default:
			return d
		}
	}
	if !waylandSession.failedAt.IsZero() && time.Since(waylandSession.failedAt) < 15*time.Second {
		return nil
	}
	detectLinuxDisplay().attachGraphicalSession()
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		waylandSession.failedAt = time.Now()
		return nil
	}
	d, err := wayland.Open()
	if err != nil {
		waylandSession.failedAt = time.Now()
		return nil
	}
	waylandSession.desk, waylandSession.failedAt = d, time.Time{}
	return d
}

func waylandWindows(desk *wayland.Desktop) []WindowInfo {
	tops := desk.Toplevels()
	out := make([]WindowInfo, 0, len(tops))
	for _, t := range tops {
		out = append(out, waylandWindowInfo(t))
	}
	return out
}

func waylandWindowInfo(t wayland.Toplevel) WindowInfo {
	win := WindowInfo{
		ID: t.ID, Title: t.Title, App: t.AppID, BundleID: t.AppID,
		X: t.X, Y: t.Y, Width: t.Width, Height: t.Height,
		OnScreen: !t.Minimized,
	}
	if e, ok := findDesktopEntry(t.AppID); ok {
		win.App, win.BundleID = e.Name, e.ID
	}
	if win.Title == "" {
		win.Title = win.App
	}
	return win
}
