package app

import "testing"

func TestNearestFreeSlotAvoidsOverlap(t *testing.T) {
	placed := [][2]float64{{100, 100}, {370, 100}}
	x, y := nearestFreeSlot(placed, 120, 110)
	if collides(placed, x, y) {
		t.Fatalf("slot (%v,%v) overlaps an existing card", x, y)
	}
	if again, againY := nearestFreeSlot(placed, 120, 110); again != x || againY != y {
		t.Fatal("placement must be deterministic across peers")
	}
	if !collides(placed, 200, 150) || collides(placed, 100, 300) {
		t.Fatal("collision uses card-sized bounding boxes")
	}
}
