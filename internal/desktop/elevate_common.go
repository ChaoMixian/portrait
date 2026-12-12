package desktop

import (
	"os"
	"path/filepath"
	"strings"
)

// ElevationConfig describes the active desktop node so OS GUI elevation can
// restart or relaunch Portrait cleanly with the same data directory.
type ElevationConfig struct {
	DataDir      string
	UIAddr       string
	MeshAddr     string
	NodeName     string
	StopEmbedded func()
}

func resolvedExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:@", r)) {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
