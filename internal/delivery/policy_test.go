package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/mailbox"
)

func immediate(string) config.DeliveryPolicy {
	return config.DeliveryPolicy{Mode: config.DeliveryModeImmediate, OnMessage: config.OnMessageDeliver}
}

// A working agent (output a moment ago) gets nothing in the default mode and
// the notice at once in the immediate mode.
func TestImmediateDeliversWhileWorking(t *testing.T) {
	r := newRig(t)
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	m := send(t, r.st, "a", "hi")
	r.step()
	if len(r.tgt.pasted()) != 0 {
		t.Fatal("idle mode pasted into a working agent")
	}
	r.l.Policy = immediate
	r.step()
	if len(r.tgt.pasted()) != 1 || state(t, r.st, m.ID) != mailbox.StateDelivered {
		t.Fatalf("immediate: pastes %d state %s", len(r.tgt.pasted()), state(t, r.st, m.ID))
	}
}

func TestImmediateHonoursBusyDraftAndHuman(t *testing.T) {
	r := newRig(t)
	r.l.Policy = immediate
	busy := true
	r.l.Busy = func(string) bool { return busy }
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	send(t, r.st, "a", "hi")
	r.step()
	if len(r.tgt.pasted()) != 0 {
		t.Fatal("pasted while a menu is up")
	}
	busy = false
	r.tgt.set(func(f *fakeTarget) { f.draft = r.clk.Now() })
	r.step()
	if len(r.tgt.pasted()) != 0 {
		t.Fatal("pasted over a human draft")
	}
	r.tgt.set(func(f *fakeTarget) { f.draft = time.Time{}; f.lastHuman = r.clk.Now() })
	r.step()
	if len(r.tgt.pasted()) != 0 {
		t.Fatal("pasted while a human types")
	}
	r.clk.Advance(6 * time.Second)
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	r.step()
	if len(r.tgt.pasted()) != 1 {
		t.Fatalf("pastes %d, want 1", len(r.tgt.pasted()))
	}
}

// Two messages in the immediate mode: the second waits ImmediateGap, not the
// idle window.
func TestImmediateGap(t *testing.T) {
	r := newRig(t)
	r.l.Policy = immediate
	send(t, r.st, "a", "one")
	send(t, r.st, "a", "two")
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	r.step()
	r.step()
	if n := len(r.tgt.pasted()); n != 1 {
		t.Fatalf("pastes %d, want 1 before the gap", n)
	}
	r.clk.Advance(ImmediateGap)
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	r.step()
	if n := len(r.tgt.pasted()); n != 2 {
		t.Fatalf("pastes %d, want 2 after the gap", n)
	}
}

func TestSpawnPolicy(t *testing.T) {
	r := newRig(t)
	pol := config.DeliveryPolicy{Mode: config.DeliveryModeIdle, OnMessage: config.OnMessageSpawn, SpawnMax: 3}
	r.l.Policy = func(string) config.DeliveryPolicy { return pol }
	var spawned []int64
	r.l.Spawn = func(ctx context.Context, name string, m mailbox.Message) (string, error) {
		spawned = append(spawned, m.ID)
		if _, err := r.st.Redirect(ctx, m.ID, name, "b"); err != nil {
			return "", err
		}
		return "b", nil
	}
	m1 := send(t, r.st, "a", "new task")
	id := m1.ID
	reply, err := r.st.Send(context.Background(), mailbox.Message{Sender: "peer", Recipient: "a", Body: "re", ReplyTo: &id})
	if err != nil {
		t.Fatal(err)
	}
	r.step()
	if len(spawned) != 1 || spawned[0] != m1.ID {
		t.Fatalf("spawned %v, want only #%d", spawned, m1.ID)
	}
	// The reply stays with a and is delivered there (a is idle).
	if got := r.tgt.pasted(); len(got) != 1 || state(t, r.st, reply.ID) != mailbox.StateDelivered {
		t.Fatalf("reply not delivered to a: %v", got)
	}

	// spawn_if_busy: an idle recipient takes the message.
	pol.OnMessage = config.OnMessageSpawnIfBusy
	spawned = nil
	r.clk.Advance(time.Minute)
	m3 := send(t, r.st, "a", "another")
	r.step()
	if len(spawned) != 0 || state(t, r.st, m3.ID) != mailbox.StateDelivered {
		t.Fatalf("spawn_if_busy on an idle agent: spawned %v state %s", spawned, state(t, r.st, m3.ID))
	}
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	m4 := send(t, r.st, "a", "while busy")
	r.step()
	if len(spawned) != 1 || spawned[0] != m4.ID {
		t.Fatalf("spawn_if_busy on a busy agent: spawned %v", spawned)
	}

	// A skipped spawn leaves the message to a.
	r.l.Spawn = func(context.Context, string, mailbox.Message) (string, error) { return "", ErrSpawnSkipped }
	r.clk.Advance(time.Minute)
	m5 := send(t, r.st, "a", "limit")
	r.tgt.set(func(f *fakeTarget) { f.lastOut = r.clk.Now() })
	r.step()
	if state(t, r.st, m5.ID) != mailbox.StateQueued {
		t.Fatal("skipped spawn: message should stay queued for a")
	}
}
