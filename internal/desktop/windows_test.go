package desktop

import (
	"net/url"
	"strings"
	"testing"
)

func TestParseWindowSpec(t *testing.T) {
	spec, ok := parseWindowSpec(`{"kind":"files","nodeId":"n1","path":"/tmp/a b","title":"Files","theme":"dark"}`)
	if !ok || spec.Kind != "files" || spec.Path != "/tmp/a b" || spec.Theme != "dark" {
		t.Fatalf("spec = %+v ok=%v", spec, ok)
	}
	for _, raw := range []string{
		`{"kind":"shell","nodeId":"n1"}`,
		`{"kind":"terminal"}`,
		`not json`,
		`{"kind":"terminal","nodeId":"n1","theme":"sepia"}`,
		`{"kind":"terminal","nodeId":"` + strings.Repeat("x", maxSpecField+1) + `"}`,
	} {
		if _, ok := parseWindowSpec(raw); ok {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func TestPopoutPath(t *testing.T) {
	path := popoutPath(windowSpec{Kind: "screen", NodeID: "n 1", WindowID: "42", WindowApp: "Safari&Co"})
	if !strings.HasPrefix(path, "/popout?") {
		t.Fatalf("path = %q", path)
	}
	query, err := url.ParseQuery(strings.TrimPrefix(path, "/popout?"))
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("node") != "n 1" || query.Get("windowApp") != "Safari&Co" || query.Has("path") || query.Has("theme") {
		t.Fatalf("query = %v", query)
	}
}
