//go:build (linux) && !android && !ios

package screen

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// desktopEntry is one installed application from an XDG .desktop file.
type desktopEntry struct {
	ID      string
	Name    string
	Exec    string
	Icon    string
	WMClass string
	Path    string
}

var desktopIndex struct {
	mu      sync.Mutex
	at      time.Time
	entries []desktopEntry
}

// xdgDataDirs lists data directories in precedence order: the user's own
// first, then XDG_DATA_DIRS (which carries Flatpak and Snap exports).
func xdgDataDirs() []string {
	var dirs []string
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		dirs = append(dirs, v)
	} else if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share"))
	}
	sys := os.Getenv("XDG_DATA_DIRS")
	if sys == "" {
		sys = "/usr/local/share:/usr/share"
	}
	for _, d := range strings.Split(sys, ":") {
		if d = strings.TrimSpace(d); d != "" {
			dirs = append(dirs, d)
		}
	}
	seen := map[string]bool{}
	out := dirs[:0]
	for _, d := range dirs {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// desktopEntries returns visible applications, refreshed at most every
// 30 seconds so launcher and window lookups stay cheap.
func desktopEntries() []desktopEntry {
	desktopIndex.mu.Lock()
	defer desktopIndex.mu.Unlock()
	if desktopIndex.entries != nil && time.Since(desktopIndex.at) < 30*time.Second {
		return desktopIndex.entries
	}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	entries := []desktopEntry{}
	for _, dir := range xdgDataDirs() {
		root := filepath.Join(dir, "applications")
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".desktop") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			id := strings.TrimSuffix(strings.ReplaceAll(rel, string(filepath.Separator), "-"), ".desktop")
			if seenID[id] {
				return nil
			}
			seenID[id] = true
			e, hidden := parseDesktopEntry(path)
			if hidden || e.Name == "" || e.Exec == "" {
				return nil
			}
			key := strings.ToLower(e.Name)
			if seenName[key] {
				return nil
			}
			seenName[key] = true
			e.ID = id
			entries = append(entries, e)
			return nil
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	desktopIndex.entries, desktopIndex.at = entries, time.Now()
	return entries
}

// findDesktopEntry resolves a desktop file id, a Wayland app_id or an X11
// WM_CLASS to its application.
func findDesktopEntry(key string) (desktopEntry, bool) {
	key = strings.TrimSuffix(strings.TrimSpace(key), ".desktop")
	if key == "" {
		return desktopEntry{}, false
	}
	lower := strings.ToLower(key)
	entries := desktopEntries()
	for _, e := range entries {
		if e.ID == key {
			return e, true
		}
	}
	for _, e := range entries {
		if strings.ToLower(e.ID) == lower || strings.ToLower(e.WMClass) == lower {
			return e, true
		}
	}
	short := lower
	if dot := strings.LastIndex(short, "."); dot >= 0 {
		short = short[dot+1:]
	}
	for _, e := range entries {
		id := strings.ToLower(e.ID)
		if dot := strings.LastIndex(id, "."); dot >= 0 {
			id = id[dot+1:]
		}
		if id == short || strings.ToLower(filepath.Base(firstField(e.Exec))) == short {
			return e, true
		}
	}
	return desktopEntry{}, false
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

func parseDesktopEntry(path string) (e desktopEntry, hidden bool) {
	e.Path = path
	f, err := os.Open(path)
	if err != nil {
		return e, true
	}
	defer f.Close()
	inMain := false
	isApp := true
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inMain = line == "[Desktop Entry]"
			continue
		}
		if !inMain {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Name":
			e.Name = strings.TrimSpace(v)
		case "Exec":
			e.Exec = strings.TrimSpace(v)
		case "Icon":
			e.Icon = strings.TrimSpace(v)
		case "StartupWMClass":
			e.WMClass = strings.TrimSpace(v)
		case "Type":
			isApp = strings.TrimSpace(v) == "Application"
		case "NoDisplay", "Hidden":
			if strings.EqualFold(strings.TrimSpace(v), "true") {
				hidden = true
			}
		}
	}
	return e, hidden || !isApp
}
