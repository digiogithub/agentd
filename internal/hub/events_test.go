package hub

import (
	"testing"

	"github.com/digiogithub/agentd/internal/team"
)

// A member that said hello before the hub's first event subscribes since 0:
// what came between both is replayed, not lost.
func TestSubscribeSinceZeroReplays(t *testing.T) {
	b := newBus("e1", 8)
	defer b.close()
	all := func(ringEntry) bool { return true }
	b.publish(ringEntry{ev: team.Event{Kind: team.EventRoster}}, nil)
	for _, c := range []struct {
		epoch string
		want  int
	}{{"e1", 1}, {"", 0}} {
		s, seq := b.subscribe(all, 0, c.epoch)
		if s == nil || seq != 1 || len(s.replay) != c.want || s.firstResync != "" {
			t.Fatalf("epoch %q: %+v seq %d, want %d replayed", c.epoch, s, seq, c.want)
		}
		b.unsubscribe(s)
	}
}
