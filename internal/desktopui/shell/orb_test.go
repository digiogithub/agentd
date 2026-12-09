package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestPlaceNear(t *testing.T) {
	wa := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}
	// Orb in the bottom-right corner: the window goes to its left, bottom aligned.
	ox, oy := wa.Width-orbSize-20, wa.Height-orbSize-20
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

func TestOrbStart(t *testing.T) {
	primary := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}
	second := mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 1024}
	areas := []mygo.Rectangle{primary, second}
	cx, cy := (1920-orbSize)/2, (1040-orbSize)/2
	cases := []struct {
		name   string
		x, y   int
		ok     bool
		wx, wy int
	}{
		{"none saved: centred on the primary", 0, 0, false, cx, cy},
		{"saved on the primary", 100, 200, true, 100, 200},
		{"saved on the second display", 2500, 900, true, 2500, 900},
		{"display gone: centred again", 3500, 300, true, cx, cy},
		{"partly off screen: centred again", 1900, 500, true, cx, cy},
	}
	for _, c := range cases {
		if x, y := orbStart(areas, c.x, c.y, c.ok); x != c.wx || y != c.wy {
			t.Errorf("%s: got %d,%d, want %d,%d", c.name, x, y, c.wx, c.wy)
		}
	}
	if x, y := orbStart(nil, 10, 10, true); x != 0 || y != 0 {
		t.Errorf("no display: %d,%d", x, y)
	}
}

func TestClampTo(t *testing.T) {
	wa := mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 1024}
	if x, y := clampTo(wa, 3190, -5, orbSize, orbSize); x != 1920+1280-orbSize || y != 0 {
		t.Errorf("clamp: %d,%d", x, y)
	}
	if x, y := clampTo(wa, 2000, 500, orbSize, orbSize); x != 2000 || y != 500 {
		t.Errorf("inside moved: %d,%d", x, y)
	}
}

func TestOrbDrag(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var d orbDrag

	// A press released without moving past the slop is a click.
	d.press(30, 30, 500, 400)
	if _, _, ok := d.move(32, 31, t0); ok {
		t.Fatal("moved within the slop")
	}
	if d.release() {
		t.Fatal("click taken for a drag")
	}
	if d.on {
		t.Fatal("still pressed after release")
	}

	// A press that moves drags: the orb moves by the pointer's offset from
	// the press point, at most once per dragStep.
	d.press(30, 30, 500, 400)
	dx, dy, ok := d.move(40, 25, t0)
	if !ok || dx != 10 || dy != -5 {
		t.Fatalf("first move: %d,%d,%v", dx, dy, ok)
	}
	if _, _, ok := d.move(45, 25, t0.Add(dragStep/2)); ok {
		t.Fatal("moved again before dragStep")
	}
	if dx, _, ok := d.move(45, 25, t0.Add(dragStep)); !ok || dx != 15 {
		t.Fatalf("second move: %d,%v", dx, ok)
	}
	// Back at the press point (the orb caught up): nothing to do.
	if _, _, ok := d.move(30, 30, t0.Add(3*dragStep)); ok {
		t.Fatal("moved by zero")
	}
	if !d.release() {
		t.Fatal("drag taken for a click")
	}
	if d.wx != 500 || d.wy != 400 {
		t.Fatalf("press position lost: %d,%d", d.wx, d.wy)
	}
}
