//go:build darwin && !android && !ios

package tunhelper

import (
	"strings"
	"testing"
)

func TestDarwinInstallScriptHeredocTerminator(t *testing.T) {
	script := InstallScript("/Applications/Portrait.app/Contents/MacOS/portrait", "/Users/test/.portrait", 501, 20)
	if !strings.Contains(script, "\nEOF\n") {
		t.Fatalf("InstallScript must terminate heredoc EOF on its own line:\n%s", script)
	}
	if !strings.Contains(script, "codesign --force --sign -") {
		t.Fatalf("InstallScript must sign the standalone helper:\n%s", script)
	}
}
