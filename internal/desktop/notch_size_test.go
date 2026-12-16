package desktop

import "testing"

func TestParseNotchSize(t *testing.T) {
	valid := map[string]notchSize{
		`{"w":600,"h":182}`:   {Width: 600, Height: 182},
		`{"w":1,"h":1}`:       {Width: 240, Height: 40},
		`{"w":2000,"h":2000}`: {Width: 900, Height: 900},
	}
	for raw, want := range valid {
		got, ok := parseNotchSize(raw)
		if !ok {
			t.Fatalf("rejected %s", raw)
		}
		if got != want {
			t.Fatalf("parseNotchSize(%s) = %+v, want %+v", raw, got, want)
		}
	}
	for _, raw := range []string{"", "nope", `{"w":"wide","h":180}`, `{"w":0}`} {
		if _, ok := parseNotchSize(raw); ok {
			t.Fatalf("accepted %q", raw)
		}
	}
}
