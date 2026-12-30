package outlook

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/msgraph/msgraphtest"
)

func look(t *testing.T, dir, folder, state string) (watchext.Result, error) {
	t.Helper()
	r := watchext.Request{Options: map[string]string{"folder": folder}, Dir: dir, Log: slog.New(slog.DiscardHandler)}
	if state != "" {
		r.State = []byte(state)
	}
	return poll(context.Background(), r)
}

func TestPoll(t *testing.T) {
	var first, base string
	dir, g := msgraphtest.New(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Prefer"), "ImmutableId") {
			t.Errorf("Prefer = %q", r.Header.Get("Prefer"))
		}
		switch r.URL.Path + "?" + r.URL.Query().Get("t") {
		case "/me/mailFolders/inbox/messages/delta?":
			first = r.URL.Query().Get("$filter")
			fmt.Fprintf(w, `{"value":[],"@odata.deltaLink":"%s/d?t=1"}`, base)
		case "/d?1":
			fmt.Fprintf(w, `{"value":[{"id":"m2","subject":"Second","bodyPreview":"two\r\n lines","from":{"emailAddress":{"name":"Ana","address":"ana@example.com"}},
 "toRecipients":[{"emailAddress":{"name":"b@example.com","address":"b@example.com"}}],"receivedDateTime":"2099-01-02T00:00:00Z","webLink":"https://outlook.example/m2","isRead":false,"importance":"high"}],
 "@odata.nextLink":"%s/d?t=2"}`, base)
		case "/d?2":
			fmt.Fprintf(w, `{"value":[{"id":"m1","subject":"First","from":{"emailAddress":{"address":"x@example.com"}},"receivedDateTime":"2099-01-01T00:00:00Z","isRead":true},
 {"id":"gone","@removed":{"reason":"deleted"}},{"id":"old","subject":"read now","receivedDateTime":"2020-01-01T00:00:00Z"},
 {"id":"draft","isDraft":true,"receivedDateTime":"2099-01-01T00:00:00Z"}],"@odata.deltaLink":"%s/d?t=3"}`, base)
		case "/d?3":
			w.WriteHeader(410)
			fmt.Fprint(w, `{"error":{"code":"syncStateNotFound","message":"x"}}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	base = g
	r, err := look(t, dir, "Inbox", "")
	if err != nil || len(r.Events) != 0 || !strings.HasPrefix(first, "receivedDateTime ge 20") {
		t.Fatalf("%+v %v %q", r, err, first)
	}
	r, err = look(t, dir, "Inbox", string(r.State))
	if err != nil || len(r.Events) != 2 || r.Events[0].Key != "m1" {
		t.Fatalf("%+v %v", r, err)
	}
	e := r.Events[1]
	if e.Title != "Ana <ana@example.com>: Second" || e.Text != "two lines" || e.Link != "https://outlook.example/m2" || e.Fields["to"] != "b@example.com" || e.Fields["unread"] != "true" {
		t.Fatalf("%+v", e)
	}
	// An expired link starts again from the last message, not from now.
	r, err = look(t, dir, "Inbox", string(r.State))
	if err != nil || first != "receivedDateTime ge 2099-01-02T00:00:00Z" || !strings.Contains(string(r.State), "/d?t=1") {
		t.Fatalf("%s %v %q", r.State, err, first)
	}
}

func TestFolderByName(t *testing.T) {
	asked := ""
	dir, g := "", ""
	dir, g = msgraphtest.New(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/me/mailFolders":
			fmt.Fprint(w, `{"value":[{"id":"A","displayName":"Otros"}]}`)
		case "/me/mailFolders/inbox/childFolders":
			fmt.Fprint(w, `{"value":[{"id":"B=","displayName":"Alertas"}]}`)
		default:
			asked = r.URL.Path
			fmt.Fprintf(w, `{"value":[],"@odata.deltaLink":"%s/d"}`, g)
		}
	})
	if _, err := look(t, dir, "alertas", ""); err != nil || asked != "/me/mailFolders/B=/messages/delta" {
		t.Fatal(err, asked)
	}
	if _, err := look(t, dir, "none", ""); err == nil || !strings.Contains(err.Error(), "no mail folder") {
		t.Fatal(err)
	}
}
