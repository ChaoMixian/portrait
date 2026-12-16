package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestDiffNodes(t *testing.T) {
	prev := nodeIndex([]NodeStatus{
		{ID: "self", Name: "me", Online: true, Self: true},
		{ID: "a", Name: "alpha", Online: false},
		{ID: "b", Name: "bravo", Online: true},
		{ID: "c", Name: "charlie", Online: true},
	})
	next := []NodeStatus{
		{ID: "self", Name: "me", Online: false, Self: true},
		{ID: "a", Name: "alpha", Online: true, MeshIP: "10.0.0.2"},
		{ID: "b", Name: "bravo", Online: false},
		{ID: "c", Name: "charlie", Online: false},
		{ID: "d", Name: "delta", Online: true},
	}
	events := diffNodes(prev, next)
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Kind != notchKindOnline || events[0].Name != "alpha" || events[0].Count != 1 || events[0].MeshIP != "10.0.0.2" {
		t.Fatalf("online event = %+v", events[0])
	}
	if events[1].Kind != notchKindOffline || events[1].Name != "bravo" || events[1].Count != 2 {
		t.Fatalf("offline event = %+v", events[1])
	}
}

func TestDiffNodesQuietWhenUnchanged(t *testing.T) {
	nodes := []NodeStatus{{ID: "a", Name: "alpha", Online: true}}
	if events := diffNodes(nodeIndex(nodes), nodes); len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
}

func TestDimIcon(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{A: 200})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	out, err := png.Decode(bytes.NewReader(dimIcon(buf.Bytes(), 0.5)))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := out.At(0, 0).RGBA(); a>>8 != 100 {
		t.Fatalf("alpha = %d, want 100", a>>8)
	}
}
