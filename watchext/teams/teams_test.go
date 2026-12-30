package teams

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/msgraph/msgraphtest"
)

const st0 = `{"start":"2026-12-01T00:00:00Z","last":"2026-12-01T10:00:00Z"}`

func look(dir, chats, state string) (watchext.Result, error) {
	return poll(context.Background(), watchext.Request{Options: map[string]string{"chats": chats}, Dir: dir, State: []byte(state), Log: slog.New(slog.DiscardHandler)})
}

func TestPoll(t *testing.T) {
	filter := ""
	dir, _ := msgraphtest.New(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/me/chats":
			fmt.Fprint(w, `{"value":[
 {"id":"19:a@thread.v2","topic":"Ops","chatType":"group","webUrl":"https://teams.example/a","lastMessagePreview":{"createdDateTime":"2026-12-01T10:05:00Z"}},
 {"id":"19:n@thread.v2","lastMessagePreview":null},
 {"id":"19:b@thread.v2","chatType":"oneOnOne","lastMessagePreview":{"createdDateTime":"2026-12-01T08:00:00Z"}}]}`)
		case "/chats/19:a@thread.v2/messages":
			filter = r.URL.Query().Get("$filter")
			fmt.Fprint(w, `{"value":[
 {"id":"3","messageType":"message","createdDateTime":"2026-12-01T10:05:00Z","from":{"user":{"id":"u2","displayName":"Eva"}},"body":{"contentType":"html","content":"<p>build &amp; <b>deploy</b> failed</p><p>help</p>"}},
 {"id":"2","messageType":"message","createdDateTime":"2026-12-01T10:04:00Z","from":{"user":{"id":"me-1","displayName":"Ana"}},"body":{"contentType":"text","content":"mine"}},
 {"id":"1","messageType":"systemEventMessage","createdDateTime":"2026-12-01T10:03:00Z","body":{"content":"x"}},
 {"id":"0","messageType":"message","createdDateTime":"2026-11-01T10:03:00Z","from":{"user":{"id":"u2"}},"body":{"content":"edited"}}]}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	r, err := look(dir, "", st0)
	if err != nil || len(r.Events) != 1 || filter != "lastModifiedDateTime gt 2026-12-01T09:58:00.000Z" {
		t.Fatalf("%+v %v %q", r, err, filter)
	}
	if e := r.Events[0]; e.Title != "Eva in Ops:" || e.Text != "build & deploy failed\nhelp" || e.Key != "19:a@thread.v2/3" {
		t.Fatalf("%+v", e)
	}
	var st state
	_ = json.Unmarshal(r.State, &st)
	if st.Last.Format("15:04") != "10:05" || len(st.Owed) != 0 {
		t.Fatalf("%s", r.State)
	}
	if r, err := look(dir, "19:zz@thread.v2", st0); err != nil || len(r.Events) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// More chats than one look reads: none is lost.
func TestManyChats(t *testing.T) {
	read := map[string]string{}
	dir, _ := msgraphtest.New(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/me/chats" {
			read[r.URL.Path] = r.URL.Query().Get("$filter")
			fmt.Fprint(w, `{"value":[]}`)
			return
		}
		var l []string
		for i := 45; i > 0; i-- {
			l = append(l, fmt.Sprintf(`{"id":"19:%d@x","lastMessagePreview":{"createdDateTime":"2026-12-01T11:%02d:00Z"}}`, i, i))
		}
		fmt.Fprint(w, `{"value":[`+strings.Join(l, ",")+`]}`)
	})
	s := st0
	for range 3 {
		r, err := look(dir, "", s)
		if err != nil {
			t.Fatal(err)
		}
		s = string(r.State)
	}
	if len(read) != 45 {
		t.Fatalf("read %d chats", len(read))
	}
	if f := read["/chats/19:1@x/messages"]; !strings.Contains(f, "T09:58") {
		t.Fatal(f)
	}
}

func TestForbidden(t *testing.T) {
	dir, _ := msgraphtest.New(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	if _, err := look(dir, "", st0); err == nil || !strings.Contains(err.Error(), "--teams") {
		t.Fatal(err)
	}
}
