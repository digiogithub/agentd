package telegram

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
)

func TestPoll(t *testing.T) {
	offset := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot12:ab/getUpdates" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"ok":false,"description":"Unauthorized"}`)
			return
		}
		offset = r.URL.Query().Get("offset")
		fmt.Fprint(w, `{"ok":true,"result":[
 {"update_id":7,"message":{"message_id":1,"date":1700000000,"text":"hola","from":{"id":5,"username":"ana"},"chat":{"id":5,"username":"ana"}}},
 {"update_id":8,"message":{"message_id":2,"date":1700000000,"caption":"look","from":{"id":5,"first_name":"Ana","last_name":"B"},"chat":{"id":-100123,"title":"Ops"}}},
 {"update_id":9,"channel_post":{"message_id":3,"date":1700000000,"text":"post","chat":{"id":-1009,"title":"News"}}},
 {"update_id":10,"other":{}}]}`)
	}))
	defer srv.Close()
	o := map[string]string{"token": "12:ab", "api": srv.URL}
	if err := validate(o); err != nil {
		t.Fatal(err)
	}
	r, err := poll(context.Background(), watchext.Request{Options: o})
	if err != nil || len(r.Events) != 3 || string(r.State) != "10" || offset != "" {
		t.Fatalf("%+v %v offset %q", r, err, offset)
	}
	for i, want := range []string{"@ana:", "Ana B in Ops:", "News:"} {
		if r.Events[i].Title != want {
			t.Errorf("title %d = %q", i, r.Events[i].Title)
		}
	}
	o["chats"] = "-100123, 1"
	r, err = poll(context.Background(), watchext.Request{Options: o, State: r.State})
	if err != nil || len(r.Events) != 1 || r.Events[0].Text != "look" || offset != "11" {
		t.Fatalf("%+v %v offset %q", r, err, offset)
	}
	o["token"] = "secret"
	if _, err := poll(context.Background(), watchext.Request{Options: o}); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Fatalf("err = %v", err)
	}
	srv.Close()
	if _, err := poll(context.Background(), watchext.Request{Options: o}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("the error carries the token: %v", err)
	}
}

func TestValidate(t *testing.T) {
	for _, o := range []map[string]string{{"api": "http://example.com"}, {"api": "https://a:b@example.com"}, {"api": "https://example.com", "chats": "@x"}} {
		if validate(o) == nil {
			t.Errorf("%v accepted", o)
		}
	}
}
