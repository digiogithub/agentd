package hub

// Hub event bus and op subscribe (design §8.1), modelled on the daemon's bus
// (internal/daemon/events.go): publish never blocks, a replay ring of
// team.EventRing events serves since_seq, a subscriber whose bounded queue
// overflows gets one resync and continues live.

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/team"
)

// Bus sizes.
const (
	subscriberQueue = 256
	byeTimeout      = 2 * time.Second
	byeWait         = 3 * time.Second
)

// Resync reasons (team.ResyncEvent.Reason), the daemon's words.
const (
	ResyncOverflow     = "overflow"
	ResyncSinceTooOld  = "since_seq_too_old"
	ResyncEpochChanged = "epoch_mismatch"
)

// ringEntry is an event plus its audience (never sent).
type ringEntry struct {
	ev     team.Event
	admins bool   // only admin members
	to     string // only this user ("" = everyone allowed)
	about  string // the user the event is about (pending callers see their own)
	host   string // only this tunnel host key ("" = every host of the audience)
}

type subscriber struct {
	match       func(ringEntry) bool
	ch          chan team.Event
	quit        chan struct{}
	replay      []team.Event
	firstResync string
}

type bus struct {
	epoch string

	mu     sync.Mutex
	seq    uint64
	ring   []ringEntry
	subs   map[*subscriber]struct{}
	closed bool
	wg     sync.WaitGroup
}

func newBus(epoch string, ring int) *bus {
	if ring <= 0 {
		ring = team.EventRing
	}
	return &bus{epoch: epoch, ring: make([]ringEntry, ring), subs: map[*subscriber]struct{}{}}
}

func rawOf(data any) json.RawMessage {
	if data == nil {
		return nil
	}
	b, _ := json.Marshal(data)
	return b
}

func (b *bus) control(kind string, data any) team.Event {
	return team.Event{Epoch: b.epoch, Time: time.Now().UTC(), Kind: kind, Data: rawOf(data)}
}

// publish appends an event and fans it out without blocking. The match
// functions of subscribers are called with b.mu held (they may take the
// server's state lock, never the other way round).
func (b *bus) publish(e ringEntry, data any) {
	e.ev.Data = rawOf(data)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.seq++
	e.ev.Seq, e.ev.Epoch, e.ev.Time = b.seq, b.epoch, time.Now().UTC()
	b.ring[b.seq%uint64(len(b.ring))] = e
	for s := range b.subs {
		if !s.match(e) {
			continue
		}
		select {
		case s.ch <- e.ev:
		default:
			for drained := false; !drained; {
				select {
				case <-s.ch:
				default:
					drained = true
				}
			}
			s.ch <- b.control(team.EventResync, team.ResyncEvent{Reason: ResyncOverflow})
		}
	}
}

// subscribe registers a subscriber atomically with the replay selection. It
// returns nil when the bus is closed.
func (b *bus) subscribe(match func(ringEntry) bool, sinceSeq uint64, epoch string) (*subscriber, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, 0
	}
	s := &subscriber{match: match, ch: make(chan team.Event, subscriberQueue), quit: make(chan struct{})}
	n := uint64(len(b.ring))
	switch {
	case epoch != "" && epoch != b.epoch:
		s.firstResync = ResyncEpochChanged
	case epoch != "": // 0 too: hello said it before the first event
		oldest := uint64(1)
		if b.seq > n {
			oldest = b.seq - n + 1
		}
		if sinceSeq > b.seq || sinceSeq+1 < oldest {
			s.firstResync = ResyncSinceTooOld
			break
		}
		for seq := sinceSeq + 1; seq <= b.seq; seq++ {
			if e := b.ring[seq%n]; match(e) {
				s.replay = append(s.replay, e.ev)
			}
		}
	}
	b.subs[s] = struct{}{}
	b.wg.Add(1)
	return s, b.seq
}

func (b *bus) unsubscribe(s *subscriber) {
	b.mu.Lock()
	delete(b.subs, s)
	b.mu.Unlock()
	b.wg.Done()
}

func (b *bus) lastSeq() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

// close stops publishing and tells every subscriber to say bye; it returns
// once they finished or after byeWait.
func (b *bus) close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		for s := range b.subs {
			close(s.quit)
		}
	}
	b.mu.Unlock()
	done := make(chan struct{})
	go func() { b.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(byeWait):
	}
}
