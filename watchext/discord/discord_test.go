package discord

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

const ch = "100000000000000001"

func TestPoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot tok" || !strings.HasPrefix(r.Header.Get("User-Agent"), "DiscordBot (") {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message":"401: Unauthorized","code":0}`)
			return
		}
		switch r.URL.String() {
		case "/channels/" + ch:
			fmt.Fprint(w, `{"id":"`+ch+`","name":"ops","guild_id":"7"}`)
		case "/channels/" + ch + "/messages?limit=1":
			fmt.Fprint(w, `[{"id":"99","content":"before"}]`)
		case "/channels/" + ch + "/messages?limit=100&after=99":
			fmt.Fprint(w, `[{"id":"102","type":0,"content":"","author":{"username":"hook","bot":true},"embeds":[{"title":"Build","description":"failed"}]},
 {"id":"101","type":7,"content":"","author":{"username":"new"}},
 {"id":"100","type":19,"content":"hi","timestamp":"2026-12-01T10:00:00.123000+00:00","author":{"id":"5","username":"ana","global_name":"Ana"}}]`)
		case "/channels/" + ch + "/messages?limit=100&after=102":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}))
	defer srv.Close()
	old := api
	api = srv.URL
	defer func() { api = old }()
	r := watchext.Request{Options: map[string]string{"token": "tok", "channels": ch}, Log: slog.New(slog.DiscardHandler)}
	res, err := poll(context.Background(), r)
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	r.State = res.State
	if res, err = poll(context.Background(), r); err != nil || len(res.Events) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if e := res.Events[0]; e.Title != "Ana in #ops:" || e.Text != "hi" || e.Link != "https://discord.com/channels/7/"+ch+"/100" || e.Time.Year() != 2026 {
		t.Errorf("%+v", e)
	}
	if e := res.Events[1]; e.Text != "Build\nfailed" || e.Fields["bot"] != "true" {
		t.Errorf("%+v", e)
	}
	r.State = res.State
	if res, err = poll(context.Background(), r); err != nil || len(res.Events) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	r.Options["token"] = "wrong"
	if _, err = poll(context.Background(), r); err == nil || !strings.Contains(err.Error(), "Unauthorized") || strings.Contains(err.Error(), "wrong") {
		t.Fatal(err)
	}
}
