package desktop

import (
	"strings"
	"testing"
)

func TestParseMenuCommand(t *testing.T) {
	valid := []string{
		`{"type":"navigate","page":"machines"}`,
		`{"type":"focus-node","nodeId":"n1"}`,
		`{"type":"open-window","spec":{"kind":"terminal","nodeId":"n1"}}`,
		`{"type":"shortcuts"}`,
	}
	for _, raw := range valid {
		if _, ok := parseMenuCommand(raw); !ok {
			t.Fatalf("rejected %s", raw)
		}
	}
	invalid := []string{
		`{"type":"navigate","page":"evil"}`,
		`{"type":"eval"}`,
		`{"type":"open-window"}`,
		`{"type":"open-window","spec":{"kind":"shell","nodeId":"n1"}}`,
		`{"type":"focus-node"}`,
		`nope`,
	}
	for _, raw := range invalid {
		if _, ok := parseMenuCommand(raw); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestMenuCommandScriptEscapes(t *testing.T) {
	script := menuCommandScript(menuCommand{Type: "focus-node", NodeID: `"</script>`})
	if !strings.Contains(script, `\"\u003c/script\u003e`) {
		t.Fatalf("script = %s", script)
	}
}
