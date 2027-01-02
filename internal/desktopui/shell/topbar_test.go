package shell

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestTopBarPlacement(t *testing.T) {
	wa := mygo.Rectangle{X: 100, Y: 30, Width: 1920, Height: 1050}
	w := TopBarClosedW
	// Unset or out-of-range fractions mean the centre.
	for _, f := range []float64{0, -1, 2, 0.5} {
		if x := topBarX(wa, f, w); x != 100+960-w/2 {
			t.Errorf("frac %v: x %d", f, x)
		}
	}
	// Kept inside the work area at both ends.
	if x := topBarX(wa, 0.001, w); x != 100 {
		t.Errorf("left: x %d", x)
	}
	if x := topBarX(wa, 1, w); x != 100+1920-w {
		t.Errorf("right: x %d", x)
	}
	// A wider open panel keeps the same centre.
	f := 0.25
	closed, open := topBarX(wa, f, TopBarClosedW), topBarX(wa, f, TopBarOpenW)
	if closed+TopBarClosedW/2 != open+TopBarOpenW/2 {
		t.Errorf("centre moved: %d vs %d", closed+TopBarClosedW/2, open+TopBarOpenW/2)
	}
	// Dropped near the centre snaps to it; elsewhere the fraction round-trips.
	mid := 100 + 960 - w/2
	if f := topBarFracAt(wa, mid+topBarSnap, w); f != 0.5 {
		t.Errorf("snap: %v", f)
	}
	if f := topBarFracAt(wa, mid+topBarSnap+1, w); f == 0.5 {
		t.Error("no snap expected")
	}
	x := 100 + 300
	if got := topBarX(wa, topBarFracAt(wa, x, w), w); got != x {
		t.Errorf("round trip: %d, want %d", got, x)
	}
	if f := topBarFracAt(mygo.Rectangle{}, 5, w); f != 0.5 {
		t.Errorf("empty work area: %v", f)
	}
}
