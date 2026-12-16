package buildinfo

import "strings"

var (
	Version   = "0.2.0"
	Build     = "dev"
	Commit    = "dev"
	BuildTime = ""
)

// Fingerprint identifies the exact build a privileged helper was started from.
// Version alone is not enough for dev builds and rebuilds of the same release.
func Fingerprint() string {
	parts := make([]string, 0, 4)
	for _, part := range []string{Version, Build, Commit, BuildTime} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "+")
}
