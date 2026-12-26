package kit

import (
	"hash/fnv"

	"github.com/egoist/mygo/ui"
)

// accountHues are the colours of accounts without a configured one: mid
// tones of distinct hues that read on the dark and the light background.
var accountHues = []string{
	"#E5534B", // red
	"#D9822B", // orange
	"#B8961A", // ochre
	"#3FA672", // green
	"#1F9AAE", // teal
	"#4C7FD9", // blue
	"#8A63D2", // violet
	"#C454A6", // magenta
}

// AccountColor is the colour of a session account (harness profile): color
// when it is "#RRGGBB", else a stable hue derived from id, so the same id has
// the same colour everywhere.
func AccountColor(id, color string) ui.Color {
	if validHex6(color) {
		return ui.Hex(color)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return ui.Hex(accountHues[h.Sum32()%uint32(len(accountHues))])
}

func validHex6(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		ch := s[i]
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f' || ch >= 'A' && ch <= 'F') {
			return false
		}
	}
	return true
}

// AccountChip is the small tag naming a session's account: a dot in the
// account colour and the name in the text colour (never colour alone).
func AccountChip(c *ui.Context, name string, col ui.Color) ui.Element {
	t := Current()
	return ui.Row(c).Padding(2, 8).Gap(5).Radius(999).Background(col.Alpha(0.16)).Border(1, col.Alpha(0.55)).
		AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(7, 7).Radius(4).Background(col)
		ui.Text(c, name).FontSize(11).FontWeight(600).TextColor(t.Text).SingleLine()
	})
}

// AccountStripe is the thin bar in the account colour on the left edge of a
// list card (an absolute child: build it inside the card).
func AccountStripe(c *ui.Context, col ui.Color) ui.Element {
	return ui.Box(c).Absolute().Top(10).Bottom(10).Left(0).Width(4).Radius(2).Background(col).PassThrough()
}
