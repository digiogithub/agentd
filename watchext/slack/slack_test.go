package slack

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
)

func serve(t *testing.T, h http.HandlerFunc) {
	srv := httptest.NewServer(h)
	old := api
	api = srv.URL + "/"
	t.Cleanup(func() { srv.Close(); api = old })
}

func look(channels, state string) (watchext.Result, error) {
	r := watchext.Request{Options: map[string]string{"token": "xoxb-secret", "channels": channels}, Log: slog.New(slog.DiscardHandler)}
	if state != "" {
		r.State = []byte(state)
	}
	return poll(context.Background(), r)
}

func TestPoll(t *testing.T) {
	limited := false
	asked := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer xoxb-secret" {
			t.Error("no token")
		}
		switch r.URL.Path + " " + q.Get("channel") + q.Get("user") + q.Get("cursor") {
		case "/conversations.history C0000001":
			if q.Get("oldest") != "100.000001" {
				t.Errorf("oldest %q", q.Get("oldest"))
			}
			fmt.Fprint(w, `{"ok":true,"has_more":true,"response_metadata":{"next_cursor":"p2"},"messages":[
 {"type":"message","subtype":"bot_message","bot_id":"B1","username":"Grafana","text":"","ts":"103.000001","attachments":[{"title":"CPU high","text":"web1","fallback":"f"}]},
 {"type":"message","subtype":"channel_join","user":"U2","text":"joined","ts":"102.000001"}]}`)
		case "/conversations.history C0000001p2":
			fmt.Fprint(w, `{"ok":true,"messages":[{"type":"message","user":"U1","text":"a &lt;b&gt; &amp; c","ts":"101.000001"}]}`)
		case "/conversations.history C0000002":
			if limited {
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(429)
				return
			}
			fmt.Fprint(w, `{"ok":true,"messages":[]}`)
		case "/users.info U1":
			asked++
			fmt.Fprint(w, `{"ok":true,"user":{"name":"ana","profile":{"display_name":"Ana"}}}`)
		case "/conversations.info C0000001":
			fmt.Fprint(w, `{"ok":false,"error":"missing_scope","needed":"channels:read"}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	state := `{"last":{"C0000001":"100.000001","C0000002":"50.000000"}}`
	r, err := look("C0000001,C0000002", state)
	if err != nil || len(r.Events) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if e := r.Events[0]; e.Title != "Ana in #C0000001:" || e.Text != "a <b> & c" || e.Time.Unix() != 101 || e.Fields["bot"] != "false" {
		t.Errorf("%+v", e)
	}
	if e := r.Events[1]; e.Title != "Grafana in #C0000001:" || e.Text != "CPU high\nweb1" || e.Fields["bot"] != "true" {
		t.Errorf("%+v", e)
	}
	if s := string(r.State); !strings.Contains(s, `"C0000001":"103.000001"`) || !strings.Contains(s, `"U1":"Ana"`) || asked != 1 {
		t.Errorf("%s asked %d", s, asked)
	}
	// A rate limit after the first channel keeps what was read.
	limited = true
	if r, err := look("C0000001,C0000002", state); err != nil || len(r.Events) != 2 || !strings.Contains(string(r.State), `"C0000002":"50.000000"`) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := look("C0000002", state); err == nil || !strings.Contains(err.Error(), "retry after 30s") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestScope(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error":"missing_scope","needed":"channels:history"}`)
	})
	if _, err := look("C0000001", ""); err == nil || !strings.Contains(err.Error(), "needs the scope channels:history") {
		t.Fatal(err)
	}
}
