package watch

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

const waBody = `{"object":"whatsapp_business_account","entry":[{"id":"1","changes":[
 {"field":"messages","value":{"metadata":{"display_phone_number":"34900"},"contacts":[{"wa_id":"34600","profile":{"name":"Eva"}}],"messages":[
  {"id":"wamid.1","from":"34600","timestamp":"1798000000","type":"text","text":{"body":"pedido roto"}},
  {"id":"wamid.2","from":"34600","timestamp":"1798000001","type":"image","image":{"caption":"foto","id":"9"}},
  {"id":"wamid.3","from":"34600","type":"interactive","interactive":{"type":"button_reply","button_reply":{"id":"b","title":"Sí"}}},
  {"id":"wamid.4","from":"34600","type":"reaction","reaction":{"emoji":"x"}}]}},
 {"field":"messages","value":{"statuses":[{"id":"wamid.0","status":"read"}]}},
 {"field":"smb_message_echoes","value":{"message_echoes":[{"id":"wamid.5"}]}}]}]}`

func TestWhatsAppEvents(t *testing.T) {
	evs, err := waEvents([]byte(waBody))
	if err != nil || len(evs) != 3 {
		t.Fatalf("%+v %v", evs, err)
	}
	for i, want := range []string{"pedido roto", "[image] foto", "[interactive] Sí"} {
		if evs[i].Text != want || evs[i].Title != "Eva (34600):" {
			t.Errorf("%d: %+v", i, evs[i])
		}
	}
	if evs[0].Fields["to"] != "34900" || evs[0].Time.Unix() != 1798000000 {
		t.Errorf("%+v", evs[0])
	}
	for _, b := range []string{`{}`, `[]`, `x`} {
		if _, err := waEvents([]byte(b)); err == nil {
			t.Errorf("%s accepted", b)
		}
	}
}

func TestWhatsAppWebhook(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, d: newFake()}
	r.e, err = New(Options{Dir: t.TempDir(), Tick: 20 * time.Millisecond, StateEvery: time.Hour, Hooks: ln})
	if err != nil {
		t.Fatal(err)
	}
	r.e.SetDaemon(r.d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.e.Run(ctx) }()
	defer func() { cancel(); <-done }()

	sec := filepath.Join(t.TempDir(), "app-secret")
	write(t, sec, "meta\n", 0o600)
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "wa", Def: &proto.WatchSourceDef{Type: "webhook", Format: "whatsapp", Secret: "${file:" + sec + "}"}})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "wa", BatchSec: 1})
	i := r.must(human, proto.WatchArgs{Action: proto.WatchSourceShow, Source: "wa"}).Sources[0]
	if !strings.Contains(i.Review, "whatsapp") || !strings.Contains(i.Review, sec) {
		t.Fatalf("review = %s", i.Review)
	}
	url := "http://" + ln.Addr().String() + "/hook/wa"
	get := func(q string) (int, string) {
		t.Helper()
		res, err := http.Get(url + "?" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := get("hub.mode=subscribe&hub.challenge=123&hub.verify_token=" + i.HookToken); c != 200 || b != "123" {
		t.Fatal(c, b)
	}
	for _, q := range []string{"", "hub.mode=subscribe&hub.challenge=123&hub.verify_token=meta", "hub.challenge=123&hub.verify_token=" + i.HookToken} {
		if c, b := get(q); c != 403 || strings.Contains(b, "123") {
			t.Fatal(q, c, b)
		}
	}
	post := func(secret, bearer string) int {
		t.Helper()
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(waBody))
		q, _ := http.NewRequest("POST", url, strings.NewReader(waBody))
		if secret != "" {
			q.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
		}
		if bearer != "" {
			q.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	for _, c := range []struct {
		want           int
		secret, bearer string
	}{{401, "", i.HookToken}, {401, i.HookToken, ""}, {200, "meta", ""}, {200, "meta", ""}} { // the last is a repetition
		if got := post(c.secret, c.bearer); got != c.want {
			t.Fatalf("%+v = %d", c, got)
		}
	}
	if s := r.must("a1", proto.WatchArgs{Action: proto.WatchLs}).Subs[0]; s.Matched != 3 {
		t.Fatalf("matched %d, want 3", s.Matched)
	}
}

func TestHookDef(t *testing.T) {
	for _, d := range []proto.WatchSourceDef{
		{Type: "webhook", Format: "whatsapp"},
		{Type: "webhook", Format: "other"},
		{Type: "webhook", Secret: "clear"},
		{Type: "webhook", Format: "whatsapp", Secret: "${env:X}", Items: "a"},
		{Type: "http", URL: "https://example.com", Secret: "${env:X}"},
	} {
		if _, err := normalize(d); err == nil {
			t.Errorf("%+v accepted", d)
		}
	}
}
