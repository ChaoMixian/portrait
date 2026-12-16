package desktop

import "testing"

func TestComputeTrafficLightOriginsTahoe14pt(t *testing.T) {
	// macOS 26/27 (Tahoe): 14pt buttons inside 66pt non-flipped NSTitlebarView.
	pts, ok := layoutTrafficLights(sidebarTrafficLights, 14, 14, 66, false)
	if !ok {
		t.Fatal("expected valid origins")
	}
	if pts[0].X != 24 || pts[1].X != 43 || pts[2].X != 62 {
		t.Fatalf("unexpected X positions: %+v (want 24, 43, 62)", pts)
	}
	// Left margin inside 12px-padded 76px sidebar: 24-12 = 12; right: (12+76)-(62+14) = 12.
	if pts[0].Y != 30 || pts[1].Y != 30 || pts[2].Y != 30 {
		t.Fatalf("unexpected Y positions: %+v (want 30)", pts)
	}
}

func TestComputeTrafficLightOriginsClassic12pt(t *testing.T) {
	// Pre-Tahoe macOS: 12pt buttons inside 38pt flipped or non-flipped titlebar.
	pts, ok := layoutTrafficLights(sidebarTrafficLights, 12, 12, 38, false)
	if !ok {
		t.Fatal("expected valid origins")
	}
	if pts[0].X != 25 || pts[1].X != 44 || pts[2].X != 63 {
		t.Fatalf("unexpected X positions: %+v (want 25, 44, 63)", pts)
	}
	if pts[0].Y != 4 {
		t.Fatalf("unexpected Y position: %v (want 4)", pts[0].Y)
	}
}
