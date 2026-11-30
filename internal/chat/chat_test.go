package chat

import (
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
)

func tl(texts ...string) []proto.ViewLine {
	out := make([]proto.ViewLine, len(texts))
	for i, t := range texts {
		out[i] = proto.ViewLine{Text: t, Role: "transcript"}
	}
	return out
}

func kinds(items []Item) []Kind {
	out := make([]Kind, len(items))
	for i, it := range items {
		out[i] = it.Kind
	}
	return out
}

func sameKinds(t *testing.T, items []Item, want ...Kind) {
	t.Helper()
	got := kinds(items)
	if len(got) != len(want) {
		t.Fatalf("kinds %v, want %v (%+v)", got, want, items)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kinds %v, want %v (%+v)", got, want, items)
		}
	}
}

// Command output that lost its indentation stays in the tool call once the
// harness has shown that it marks its prose.
func TestUnindentedOutputStaysInTool(t *testing.T) {
	items := FromLines(tl(
		"● Lanzo los tests.",
		"● Bash(go test ./...)",
		"  ⎿  ok   pkg/a  0.2s",
		"FAIL pkg/b",
		"--- FAIL: TestX (0.01s)",
		"",
		"● Falla TestX.",
	), LineOpts{})
	sameKinds(t, items, KindAgent, KindTool, KindAgent)
	if want := "ok   pkg/a  0.2s\nFAIL pkg/b\n--- FAIL: TestX (0.01s)"; items[1].Text != want {
		t.Fatalf("output %q, want %q", items[1].Text, want)
	}
	if items[1].Running {
		t.Fatal("a finished tool is not running")
	}
}

// While working, output under the newest tool call is output even before any
// marked prose was seen, and that call is shown as running.
func TestWorkingToolIsRunning(t *testing.T) {
	items := FromLines(tl(
		"● Bash(make build)",
		"  ⎿  compiling",
		"linking",
	), LineOpts{Working: true})
	sameKinds(t, items, KindTool)
	if !items[0].Running || items[0].Text != "compiling\nlinking" {
		t.Fatalf("tool %+v", items[0])
	}
	idle := FromLines(tl("● Bash(make build)", "  ⎿  compiling"), LineOpts{})
	if idle[0].Running {
		t.Fatal("running while idle")
	}
}

// A harness that does not mark its prose keeps the old rule when idle: an
// unmarked line after a tool call is prose.
func TestUnmarkedProseHarness(t *testing.T) {
	items := FromLines(tl(
		"✓ go vet ./...  2,5 s",
		"All checks passed.",
	), LineOpts{})
	sameKinds(t, items, KindTool, KindAgent)
}

// A blank line inside the output is kept.
func TestOutputKeepsBlankLine(t *testing.T) {
	items := FromLines(tl(
		"● Bash(cat x)",
		"  ⎿  one",
		"",
		"     two",
	), LineOpts{})
	if items[0].Text != "one\n\ntwo" {
		t.Fatalf("output %q", items[0].Text)
	}
}

// Codex draws tool output under "└".
func TestCodexOutputMark(t *testing.T) {
	items := FromLines(tl(
		"• Ran go test ./...",
		"  └ ok  pkg 0.1s",
		"    FAIL pkg/b",
		"• Hay un fallo.",
	), LineOpts{})
	sameKinds(t, items, KindTool, KindAgent)
	if items[0].Text != "ok  pkg 0.1s\nFAIL pkg/b" || items[0].Call != "" {
		t.Fatalf("tool %+v", items[0])
	}
}

func TestMergeLiveTail(t *testing.T) {
	tr := []Item{
		{Kind: KindUser, Text: "antes"},
		{Kind: KindAgent, Text: "vale"},
		{Kind: KindUser, Text: "corre   los tests\ny arregla"},
		{Kind: KindReasoning, Text: "pienso"},
		{Kind: KindAgent, Text: "Lanzo los tests."},
		{Kind: KindTool, ID: "t1", Title: "Bash(go test ./...)", Running: true},
	}
	scr := []Item{
		{Kind: KindUser, Text: "corre los tests y arregla"},
		{Kind: KindAgent, Text: "Lanzo los tests."},
		{Kind: KindTool, Title: "Bash(go test ./...)", Text: "ok pkg/a"},
		{Kind: KindSystem, Text: "…"},
		{Kind: KindAgent, Text: "Escribiendo…"},
	}
	out := Merge(tr, scr)
	if len(out) != 7 {
		t.Fatalf("merged %+v", out)
	}
	if out[5].Text != "ok pkg/a" || !out[5].Live || !out[5].Running {
		t.Fatalf("running tool %+v", out[5])
	}
	if out[6].Kind != KindAgent || out[6].Text != "Escribiendo…" || !out[6].Live {
		t.Fatalf("live tail %+v", out[6])
	}
	// The prompt is not on the screen: the transcript stands alone.
	if got := Merge(tr, scr[1:]); len(got) != len(tr) {
		t.Fatalf("no anchor %+v", got)
	}
}
