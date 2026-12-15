package buildutil

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestPlistPreservesTypesAndEscapesText(t *testing.T) {
	metadata := map[string]any{
		"bundle": "io.example.a&b", "enabled": true, "disabled": false, "version": 43,
		"groups": []string{"group.example.<mesh>"}, "empty": map[string]any{},
	}
	data, err := Plist(metadata)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Plist(metadata)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, second) {
		t.Fatal("property-list generation is nondeterministic")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	seen := map[string]int{}
	text := []string{}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			seen[token.Name.Local]++
		case xml.CharData:
			if value := strings.TrimSpace(string(token)); value != "" {
				text = append(text, value)
			}
		}
	}
	if seen["true"] != 1 || seen["false"] != 1 || seen["integer"] != 1 || seen["array"] != 1 || seen["dict"] != 2 {
		t.Fatalf("incorrect plist types: %v", seen)
	}
	all := strings.Join(text, "|")
	for _, value := range []string{"io.example.a&b", "group.example.<mesh>", "43"} {
		if !strings.Contains(all, value) {
			t.Fatalf("XML round trip lost %q", value)
		}
	}
	if _, err = Plist(map[string]any{"unsupported": func() {}}); err == nil {
		t.Fatal("unsupported value was silently serialized")
	}
}

func TestReplaceExactRejectsTemplateDrift(t *testing.T) {
	for _, source := range []string{"absent", "marker marker"} {
		if _, err := ReplaceExact(source, "marker", "patched", 1); err == nil {
			t.Fatalf("accepted changed template %q", source)
		}
	}
	if output, err := ReplaceExact("prefix marker suffix", "marker", "patched", 1); err != nil || output != "prefix patched suffix" {
		t.Fatalf("patch: %q %v", output, err)
	}
}
