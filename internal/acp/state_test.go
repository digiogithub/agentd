package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
)

type foldResult struct {
	Items      []proto.ChatItem   `json:"items"`
	Plan       []PlanEntry        `json:"plan,omitempty"`
	Mode       string             `json:"mode,omitempty"`
	Commands   []proto.ACPCommand `json:"commands,omitempty"`
	Permission *Permission        `json:"permission_seen,omitempty"`
}

// foldFixture feeds a JSONL recording of agent messages into a State:
// session/update notifications are applied, a session/request_permission is
// recorded (and kept in the result as seen) then cleared like an answer.
func foldFixture(t *testing.T, name string) (*State, foldResult) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := NewState()
	var res foldResult
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var m wireMsg
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("fixture line: %v", err)
		}
		switch m.Method {
		case MethodSessionUpdate:
			if _, err := s.ApplyNotification(m.Params); err != nil {
				t.Fatalf("apply: %v", err)
			}
		case MethodRequestPermission:
			if err := s.SetPermission(Request{ID: m.ID, Method: m.Method, Params: m.Params}); err != nil {
				t.Fatal(err)
			}
			res.Permission = s.Permission()
			s.ClearPermission()
		}
	}
	res.Items = s.Items()
	res.Plan = s.Plan()
	_, res.Mode = s.Modes()
	res.Commands = s.Commands()
	return s, res
}

func checkGolden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name+".golden.json")
	if os.Getenv("AGENTD_WRITE_VECTORS") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (AGENTD_WRITE_VECTORS=1 writes it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file:\n%s", name, got)
	}
}

func TestFoldClaudeTurn(t *testing.T) {
	s, res := foldFixture(t, "claude_turn")
	checkGolden(t, "claude_turn", res)

	items := res.Items
	kinds := []proto.ChatKind{}
	for _, it := range items {
		kinds = append(kinds, it.Kind)
	}
	want := []proto.ChatKind{proto.ChatReasoning, proto.ChatAgent, proto.ChatTool, proto.ChatTool, proto.ChatAgent, proto.ChatAgent}
	if len(kinds) != len(want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds %v, want %v", kinds, want)
		}
	}
	if items[0].Text != "The user wants the test suite run first." || items[1].Text != "I'll run the tests." {
		t.Errorf("chunks not joined: %q / %q", items[0].Text, items[1].Text)
	}
	bash := items[2]
	if bash.ID != "t-toolu_01AbCdEf" || bash.Title != "`go test ./...`" || bash.Call != "go test ./..." || bash.Running ||
		bash.OK == nil || !*bash.OK || !strings.Contains(bash.Text, "ok  \tgithub.com/example/app") || bash.Tool != "execute" {
		t.Errorf("bash tool: %+v", bash)
	}
	edit := items[3]
	if edit.OK == nil || *edit.OK || edit.Text != "File has been modified since read" || edit.Running {
		t.Errorf("edit tool: %+v", edit)
	}
	if items[4].Text != "All tests **pass**." || items[5].Text != "Anything else?" {
		t.Errorf("message ids not split: %+v %+v", items[4], items[5])
	}
	p := res.Permission
	if p == nil || string(p.RequestID) != "0" || p.Title != "`go test ./...`" || len(p.Options) != 3 || p.Options[1].OptionID != "allow" {
		t.Errorf("permission: %+v", p)
	}
	if s.Permission() != nil {
		t.Error("permission not cleared")
	}
	if len(res.Commands) != 2 || res.Commands[0].Name != "compact" {
		t.Errorf("commands: %+v", res.Commands)
	}

	// Ids are stable across an export and import, and new items go on.
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var s2 State
	if err := json.Unmarshal(b, &s2); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(s2.Items()); string(got) != mustJSON(t, items) {
		t.Fatalf("import changed items")
	}
	s2.Apply(Update{Kind: UpdateToolCallUpdate, ToolCall: &ToolCall{ToolCallID: "toolu_02XyZ", Status: strp(ToolCompleted)}})
	if it := s2.Items()[3]; it.OK == nil || !*it.OK {
		t.Errorf("tool index lost on import: %+v", it)
	}
	s2.AddUser([]ContentBlock{TextBlock("next"), ImageBlock("image/png", "AAAA")})
	last := s2.Items()[len(s2.Items())-1]
	if last.Kind != proto.ChatUser || last.Text != "next\n[image]" || last.ID != "u-5" {
		t.Errorf("user after import: %+v", last)
	}
}

func TestFoldPlan(t *testing.T) {
	_, res := foldFixture(t, "plan")
	checkGolden(t, "plan", res)
	if len(res.Plan) != 3 || res.Plan[1].Status != PlanInProgress || res.Mode != "plan" || len(res.Items) != 0 {
		t.Errorf("plan fold: %+v", res)
	}
}

func TestFoldEndTurnAndDiff(t *testing.T) {
	s := NewState()
	s.Apply(Update{Kind: UpdateAgentMessageChunk, Chunk: &ContentChunk{Content: TextBlock("a")}})
	s.EndTurn(StopEndTurn)
	s.Apply(Update{Kind: UpdateAgentMessageChunk, Chunk: &ContentChunk{Content: TextBlock("b")}})
	if items := s.Items(); len(items) != 2 {
		t.Fatalf("end turn did not close the message: %+v", items)
	}
	s.Apply(Update{Kind: UpdateToolCall, ToolCall: &ToolCall{ToolCallID: "x", Title: strp("Edit"), Status: strp(ToolInProgress),
		HasContent: true, Content: []ToolCallContent{{Type: ToolContentDiff, Path: "/f", OldText: strp("a\nb\n"), NewText: "a\nc\nd\n"}}}})
	tool := s.Items()[2]
	if tool.Meta != "+2 −1" || tool.Text != "/f\n-b\n+c\n+d" || !tool.Running {
		t.Errorf("diff: %+v", tool)
	}
	s.EndTurn(StopCancelled)
	items := s.Items()
	if items[2].Running || items[len(items)-1].Kind != proto.ChatSystem {
		t.Errorf("cancel: %+v", items)
	}
	// Unknown updates change nothing.
	rev := s.Rev()
	if s.Apply(Update{Kind: "usage_update"}) || s.Rev() != rev {
		t.Error("unknown update changed the state")
	}
}

func strp(s string) *string { return &s }

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
