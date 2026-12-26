package kit

import "testing"

func TestAccountColor(t *testing.T) {
	if got, want := AccountColor("trabajo", "#E67E22"), hex("#E67E22"); got != want {
		t.Errorf("configured colour %v, want %v", got, want)
	}
	a, b := AccountColor("personal", ""), AccountColor("personal", "")
	if a != b {
		t.Errorf("not stable: %v %v", a, b)
	}
	if AccountColor("personal", "bad") != a || AccountColor("personal", "#12345") != a {
		t.Errorf("an invalid colour should fall back to the derived one")
	}
	seen := map[[3]uint8]bool{}
	for _, id := range []string{"default", "trabajo", "personal", "cliente-a", "cliente-b", "x"} {
		c := AccountColor(id, "")
		if c.A != 255 {
			t.Errorf("%s: not opaque", id)
		}
		seen[[3]uint8{c.R, c.G, c.B}] = true
	}
	if len(seen) < 2 {
		t.Errorf("every id got the same colour")
	}
}
