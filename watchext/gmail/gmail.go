// Package gmail is the gmail extension: new Gmail messages that match a
// search, read with the user's gwork CLI.
package gmail

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/gwork"
)

func init() {
	watchext.Register(watchext.Extension{
		Name:    "gmail",
		Summary: "New Gmail messages that match a search (sender, subject and snippet), through the user's gwork login. Fields: id, thread_id, from, to, labels",
		Options: append([]watchext.Option{
			{Name: "query", Help: "Gmail search", Default: "in:inbox is:unread"},
		}, gwork.Options()...),
		Validate: func(o map[string]string) error {
			if strings.TrimSpace(o["query"]) == "" {
				return errors.New("query is empty")
			}
			return gwork.Validate(o)
		},
		Access: func(o map[string]string) []string {
			return []string{"leer el correo de Gmail que cumple «" + o["query"] + "» con " + gwork.Who(o),
				"ejecutar " + o["gwork"] + " gmail search (solo lectura)"}
		},
		Poll: poll,
	})
}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	var list []struct {
		ID       string
		ThreadID string `json:"thread_id"`
		From, To string
		Subject  string
		Date     time.Time
		Snippet  string
		Labels   []string
	}
	if err := gwork.JSON(ctx, r.Options, &list, "gmail", "search", "--max", "100", "--", r.Options["query"]); err != nil {
		return watchext.Result{}, err
	}
	var out watchext.Result
	for i := len(list) - 1; i >= 0; i-- { // oldest first
		m := list[i]
		out.Events = append(out.Events, watchext.Event{Key: m.ID, Time: m.Date, Title: m.From + ": " + m.Subject, Text: m.Snippet,
			Link:   "https://mail.google.com/mail/#all/" + m.ID,
			Fields: map[string]string{"id": m.ID, "thread_id": m.ThreadID, "from": m.From, "to": m.To, "labels": strings.Join(m.Labels, ",")}})
	}
	return out, nil
}
