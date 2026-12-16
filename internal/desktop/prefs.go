package desktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Window modes decide where workspace windows (terminal, files, remote
// desktop) open: inside the main window, or as separate native windows.
const (
	WindowModeEmbedded = "embedded"
	WindowModeNative   = "native"
)

const prefsFileName = "desktop.json"

// Prefs are the desktop-shell preferences that only exist in the native app.
type Prefs struct {
	WindowMode     string `json:"windowMode"`
	NotchEvents    bool   `json:"notchEvents"`
	GlobalShortcut bool   `json:"globalShortcut"`
}

func defaultPrefs() Prefs {
	return Prefs{WindowMode: WindowModeEmbedded, NotchEvents: true, GlobalShortcut: true}
}

func (p Prefs) normalized() Prefs {
	if p.WindowMode != WindowModeNative {
		p.WindowMode = WindowModeEmbedded
	}
	return p
}

// prefsStore persists Prefs as JSON in the data directory. Without a data
// directory the preferences live for the process only.
type prefsStore struct {
	mu    sync.RWMutex
	path  string
	prefs Prefs
}

func loadPrefs(dataDir string) *prefsStore {
	store := &prefsStore{prefs: defaultPrefs()}
	if strings.TrimSpace(dataDir) == "" {
		return store
	}
	store.path = filepath.Join(dataDir, prefsFileName)
	raw, err := os.ReadFile(store.path)
	if err != nil {
		return store
	}
	loaded := defaultPrefs()
	if json.Unmarshal(raw, &loaded) == nil {
		store.prefs = loaded.normalized()
	}
	return store
}

func (s *prefsStore) Get() Prefs {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prefs
}

// Update replaces the preferences and writes them atomically.
func (s *prefsStore) Update(next Prefs) (Prefs, error) {
	next = next.normalized()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		raw, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return s.prefs, err
		}
		tmp := s.path + ".tmp"
		if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
			return s.prefs, err
		}
		if err := os.Rename(tmp, s.path); err != nil {
			_ = os.Remove(tmp)
			return s.prefs, fmt.Errorf("desktop: save preferences: %w", err)
		}
	}
	s.prefs = next
	return next, nil
}
