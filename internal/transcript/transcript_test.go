package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/chat"
)

func decode(f Format, lines ...string) []chat.Item {
	d := NewDoc(f)
	for _, l := range lines {
		d.Apply([]byte(l))
	}
	return d.Items()
}

func TestClaudeDecode(t *testing.T) {
	items := decode(Claude,
		`{"type":"user","uuid":"u1","timestamp":"t1","message":{"role":"user","content":"corre los tests"}}`,
		`{"type":"user","uuid":"m1","isMeta":true,"message":{"role":"user","content":"cron prompt"}}`,
		`{"type":"user","uuid":"m2","message":{"role":"user","content":"<command-name>/clear</command-name>"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"thinking","thinking":"pienso"}]}}`,
		`{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"text","text":"Lanzo los tests."}]}}`,
		`{"type":"assistant","uuid":"a3","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./...","description":"run"}}]}}`,
		`{"type":"assistant","uuid":"s1","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"subagent"}]}}`,
		`not json`,
		`{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"FAIL pkg/b","is_error":true}]}}`,
		`{"type":"assistant","uuid":"a4","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_2","name":"Edit","input":{"file_path":"/x/a.go","old_string":"a","new_string":"b"}}]}}`,
		`{"type":"assistant","uuid":"a5","message":{"role":"assistant","content":[{"type":"text","text":"Arreglado."}]}}`,
	)
	want := []chat.Kind{chat.KindUser, chat.KindReasoning, chat.KindAgent, chat.KindTool, chat.KindTool, chat.KindAgent}
	if len(items) != len(want) {
		t.Fatalf("items %+v", items)
	}
	for i, k := range want {
		if items[i].Kind != k {
			t.Fatalf("item %d %+v, want kind %s", i, items[i], k)
		}
	}
	bash := items[3]
	if bash.ID != "toolu_1" || bash.Title != "Bash(go test ./...)" || bash.Text != "FAIL pkg/b" || bash.Running || bash.OK == nil || *bash.OK {
		t.Fatalf("bash %+v", bash)
	}
	edit := items[4]
	if edit.Title != "Edit(/x/a.go)" || !edit.Running {
		t.Fatalf("edit %+v", edit)
	}
	if items[0].Text != "corre los tests" || items[0].Time != "t1" {
		t.Fatalf("user %+v", items[0])
	}
}

func TestCodexDecode(t *testing.T) {
	items := decode(Codex,
		`{"timestamp":"t0","type":"session_meta","payload":{"id":"s","cwd":"/w"}}`,
		`{"timestamp":"t1","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]}}`,
		`{"timestamp":"t1","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n<cwd>/w</cwd>"}]}}`,
		`{"timestamp":"t2","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"revisa el build"}]}}`,
		`{"timestamp":"t3","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"**Checking**"}],"encrypted_content":"x"}}`,
		`{"timestamp":"t4","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"make build\",\"workdir\":\"/w\"}","call_id":"c1"}}`,
		`{"timestamp":"t5","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Chunk ID: 1\nWall time: 0.1 seconds\nProcess exited with code 2\nOutput:\nerror: x\n"}}`,
		`{"timestamp":"t6","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c2","name":"apply_patch","input":"*** Begin Patch\n*** Update File: a.go\n*** End Patch"}}`,
		`{"timestamp":"t7","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":"Exit code: 0\nWall time: 0.1 seconds\nOutput:\nSuccess."}}`,
		`{"timestamp":"t8","type":"event_msg","payload":{"type":"agent_message","message":"dup"}}`,
		`{"timestamp":"t9","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hecho."}]}}`,
	)
	want := []chat.Kind{chat.KindUser, chat.KindReasoning, chat.KindTool, chat.KindTool, chat.KindAgent}
	if len(items) != len(want) {
		t.Fatalf("items %+v", items)
	}
	for i, k := range want {
		if items[i].Kind != k {
			t.Fatalf("item %d %+v, want kind %s", i, items[i], k)
		}
	}
	mk := items[2]
	if mk.Title != "exec_command(make build)" || mk.Text != "error: x" || mk.OK == nil || *mk.OK {
		t.Fatalf("exec %+v", mk)
	}
	patch := items[3]
	if patch.Title != "apply_patch(*** Begin Patch)" || patch.Text != "Success." || patch.OK == nil || !*patch.OK || !strings.Contains(patch.Call, "Update File") {
		t.Fatalf("patch %+v", patch)
	}
}

func TestTailCompleteLinesAndReplace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte("one\ntw"), 0o600); err != nil {
		t.Fatal(err)
	}
	tl := NewTail(p)
	lines, reset, err := tl.Read()
	if err != nil || !reset || len(lines) != 1 || string(lines[0]) != "one" {
		t.Fatalf("first read %q %v %v", lines, reset, err)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("o\nthree\n")
	f.Close()
	lines, reset, err = tl.Read()
	if err != nil || reset || len(lines) != 2 || string(lines[0]) != "two" || string(lines[1]) != "three" {
		t.Fatalf("append read %q %v %v", lines, reset, err)
	}
	if lines, _, _ = tl.Read(); len(lines) != 0 {
		t.Fatalf("nothing new, got %q", lines)
	}
	// Replaced by a new file (rename over it): start over.
	q := p + ".new"
	_ = os.WriteFile(q, []byte("fresh\n"), 0o600)
	_ = os.Rename(q, p)
	lines, reset, err = tl.Read()
	if err != nil || !reset || len(lines) != 1 || string(lines[0]) != "fresh" {
		t.Fatalf("replace read %q %v %v", lines, reset, err)
	}
}
