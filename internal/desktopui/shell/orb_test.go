package shell

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestPlaceNear(t *testing.T) {
	wa := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}
	// Orb in the bottom-right corner: the window goes to its left, bottom aligned.
	ox, oy := orbCorner(wa)
	x, y := placeNear(wa, ox, oy)
	if x != ox-questionsW-gap || y+questionsH != oy+orbSize {
		t.Errorf("corner: %d,%d", x, y)
	}
	// Orb at the left edge: no room on the left, so to its right.
	x, _ = placeNear(wa, 10, 500)
	if x != 10+orbSize+gap {
		t.Errorf("left edge: x %d", x)
	}
	// Orb at the top: the window is pulled down to stay on screen.
	_, y = placeNear(wa, 1500, 5)
	if y != 0 {
		t.Errorf("top: y %d", y)
	}
	// Always inside the work area.
	for _, p := range [][2]int{{0, 0}, {1900, 1060}, {960, 540}} {
		x, y := placeNear(wa, p[0], p[1])
		if x < 0 || y < 0 || x+questionsW > wa.Width || y+questionsH > wa.Height {
			t.Errorf("off screen for %v: %d,%d", p, x, y)
		}
	}
	if !inside(wa, ox, oy, orbSize, orbSize) || inside(wa, 1900, 1070, orbSize, orbSize) {
		t.Error("inside")
	}
}
