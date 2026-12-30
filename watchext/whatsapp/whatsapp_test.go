package whatsapp

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
)

// fake writes a wacli that answers by its arguments and records them.
func fake(t *testing.T, script string) (prog, args string) {
	t.Helper()
	d := t.TempDir()
	prog, args = filepath.Join(d, "wacli"), filepath.Join(d, "args")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\necho \"$*\" >> "+args+"\ncase \"$*\" in\n"+script+"\nesac\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return prog, args
}

func look(t *testing.T, o map[string]string, state string) (watchext.Result, error) {
	t.Helper()
	if err := validate(o); err != nil {
		t.Fatal(err)
	}
	r := watchext.Request{Options: o, Log: slog.New(slog.DiscardHandler)}
	if state != "" {
		r.State = []byte(state)
	}
	return poll(context.Background(), r)
}

const ok = `*"sync health"*) echo '{"success":true,"data":{"version":1}}';;
*--checkpoint*) echo '{"success":true,"data":{"changes":null,"has_more":false,"next_checkpoint":"c1"}}';;
`

func TestPoll(t *testing.T) {
	w, args := fake(t, ok+`*"--since c1"*) echo '{"success":true,"data":{"has_more":true,"next_checkpoint":"c2","changes":[
 {"operation":"upsert","chat_jid":"34600000001@s.whatsapp.net","msg_id":"A","message_time":"2099-01-01T00:00:00Z"},
 {"operation":"upsert","chat_jid":"34600000001@s.whatsapp.net","msg_id":"A","message_time":"2099-01-01T00:00:00Z"},
 {"operation":"upsert","chat_jid":"34600000001@s.whatsapp.net","msg_id":"OLD","message_time":"2020-01-01T00:00:00Z"},
 {"operation":"delete","chat_jid":"34600000001@s.whatsapp.net","msg_id":"D","message_time":"2099-01-01T00:00:00Z"},
 {"operation":"upsert","chat_jid":"other@s.whatsapp.net","msg_id":"X","message_time":"2099-01-01T00:00:00Z"}]}}';;
*"--since c2"*) echo '{"success":true,"data":{"has_more":false,"next_checkpoint":"c3","changes":[
 {"operation":"upsert","chat_jid":"1-2@g.us","msg_id":"G","message_time":"2099-01-01T00:00:01Z"},
 {"operation":"upsert","chat_jid":"1-2@g.us","msg_id":"ME","message_time":"2099-01-01T00:00:01Z"},
 {"operation":"upsert","chat_jid":"1-2@g.us","msg_id":"BAD","message_time":"2099-01-01T00:00:01Z"}]}}';;
*"--id A"*) echo '{"success":true,"data":{"ChatJID":"34600000001@s.whatsapp.net","MsgID":"A","SenderName":"Eva","Text":"hola","Timestamp":"2099-01-01T00:00:00Z"}}';;
*"--id G"*) echo '{"success":true,"data":{"ChatJID":"1-2@g.us","ChatName":"Casa","MsgID":"G","SenderJID":"9@s.whatsapp.net","MediaType":"image","MediaCaption":"mira"}}';;
*"--id ME"*) echo '{"success":true,"data":{"ChatJID":"1-2@g.us","MsgID":"ME","FromMe":true,"Text":"mine"}}';;
*) echo "no such message" >&2; exit 1;;`)
	o := map[string]string{"wacli": w, "chats": "+34600000001, 1-2@g.us", "account": "personal"}
	r, err := look(t, o, "")
	if err != nil || len(r.Events) != 0 || !strings.Contains(string(r.State), `"c1"`) {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = look(t, o, string(r.State))
	if err != nil || len(r.Events) != 3 || !strings.Contains(string(r.State), `"c3"`) {
		t.Fatalf("%+v %v", r, err)
	}
	if e := r.Events[0]; e.Title != "Eva:" || e.Text != "hola" || e.Fields["group"] != "false" {
		t.Errorf("%+v", e)
	}
	if e := r.Events[1]; e.Title != "9@s.whatsapp.net in Casa:" || e.Text != "[image] mira" || e.Fields["group"] != "true" {
		t.Errorf("%+v", e)
	}
	if e := r.Events[2]; !strings.Contains(e.Text, "could not be read") {
		t.Errorf("%+v", e)
	}
	b, _ := os.ReadFile(args)
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.HasPrefix(l, "--read-only --json --account personal ") || strings.Contains(l, "--id X") {
			t.Errorf("ran %q", l)
		}
	}
}

func TestLostChanges(t *testing.T) {
	w, _ := fake(t, ok+`*) echo "expired checkpoint: obtain a fresh one" >&2; exit 1;;`)
	r, err := look(t, map[string]string{"wacli": w, "chats": "all"}, `{"checkpoint":"c0","start":"2026-01-01T00:00:00Z"}`)
	if err != nil || len(r.Events) != 1 || !strings.Contains(r.Events[0].Text, "may be missing") || !strings.Contains(string(r.State), `"c1"`) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSyncStopped(t *testing.T) {
	w, _ := fake(t, `*) echo "no responsive daemon" >&2; exit 1;;`)
	if _, err := look(t, map[string]string{"wacli": w, "chats": "all"}, ""); err == nil || !strings.Contains(err.Error(), "sync --follow") {
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	for _, o := range []map[string]string{{"chats": ""}, {"chats": "Mamá"}, {"chats": "all, 34600000001"}, {"chats": "--x@y"}, {"chats": "all", "account": "-a"}, {"chats": "all", "wacli": "./wacli"}} {
		if validate(o) == nil {
			t.Errorf("%v accepted", o)
		}
	}
	if w := wanted(map[string]string{"chats": "all"}); w("status@broadcast") || !w("a@g.us") {
		t.Error("all")
	}
}
