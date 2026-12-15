//go:build (linux) && !android && !ios

package tunhelper

import (
	"strings"
	"testing"
)

func TestLinuxInstallScriptHeredocTerminator(t *testing.T) {
	script := InstallScript("/usr/local/bin/portrait", 1000)
	if !strings.Contains(script, "\nEOF\n") {
		t.Fatalf("InstallScript must terminate heredoc EOF on its own line:\n%s", script)
	}
}
