//go:build !android && !ios

package screen

import (
	"context"
	"strings"
	"time"
)

func waitLaunchedWindow(ctx context.Context, beforeIDs map[string]bool, bundleID string, hints []string) (*WindowInfo, []WindowInfo) {
	normBundle := strings.ToLower(strings.TrimSpace(bundleID))
	normHints := normalizeHints(hints)
	deadline := time.Now().Add(4500 * time.Millisecond)
	started := time.Now()

	var lastWindows []WindowInfo
	for {
		select {
		case <-ctx.Done():
			return nil, lastWindows
		case <-time.After(250 * time.Millisecond):
		}

		windows, err := platformWindows()
		if err == nil {
			lastWindows = windows
		}
		elapsed := time.Since(started)

		// 1. Prefer a newly appeared window matching bundleID or name hints.
		var firstNew *WindowInfo
		for i := range windows {
			w := &windows[i]
			if beforeIDs[w.ID] || isSelfWindow(*w) {
				continue
			}
			if firstNew == nil {
				firstNew = w
			}
			if windowMatches(*w, normBundle, normHints) {
				picked := *w
				return &picked, windows
			}
		}
		// If a new non-Portrait window appeared and stayed after 750ms, treat it as the launched app.
		if firstNew != nil && elapsed >= 750*time.Millisecond {
			picked := *firstNew
			return &picked, windows
		}

		// 2. If the app was already running, match an existing window after waiting briefly for any new window.
		if elapsed >= 1200*time.Millisecond {
			if existing := findMatchingWindow(windows, normBundle, normHints); existing != nil {
				return existing, windows
			}
		}

		if time.Now().After(deadline) {
			if firstNew != nil {
				picked := *firstNew
				return &picked, windows
			}
			return findMatchingWindow(windows, normBundle, normHints), windows
		}
	}
}

func findMatchingWindow(windows []WindowInfo, normBundle string, normHints []string) *WindowInfo {
	if normBundle != "" {
		for i := range windows {
			if !isSelfWindow(windows[i]) && strings.ToLower(windows[i].BundleID) == normBundle {
				picked := windows[i]
				return &picked
			}
		}
	}
	for i := range windows {
		if !isSelfWindow(windows[i]) && windowMatches(windows[i], normBundle, normHints) {
			picked := windows[i]
			return &picked
		}
	}
	return nil
}

func isSelfWindow(w WindowInfo) bool {
	return strings.EqualFold(w.BundleID, "io.portrait.mesh")
}

func normalizeHints(hints []string) []string {
	seen := make(map[string]bool, len(hints))
	out := make([]string, 0, len(hints))
	for _, raw := range hints {
		s := strings.ToLower(strings.TrimSpace(raw))
		if len(s) < 2 || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func windowMatches(w WindowInfo, normBundle string, normHints []string) bool {
	if normBundle != "" && strings.ToLower(w.BundleID) == normBundle {
		return true
	}
	app := strings.ToLower(strings.TrimSpace(w.App))
	title := strings.ToLower(strings.TrimSpace(w.Title))
	for _, h := range normHints {
		if app != "" && (strings.Contains(app, h) || strings.Contains(h, app)) {
			return true
		}
		if title != "" && strings.Contains(title, h) {
			return true
		}
	}
	return false
}
