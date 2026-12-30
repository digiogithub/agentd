// Package teams is the teams extension: new messages of the user's Microsoft
// Teams chats, read with Microsoft Graph.
package teams

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/msgraph"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

const (
	maxChats = 20 // read at each look
	maxOwed  = 120
	maxPages = 10              // of the list, and of each chat
	overlap  = 2 * time.Minute // messages can show up late
)

func init() {
	watchext.Register(watchext.Extension{
		Name: "teams",
		Summary: "New messages others write in your Microsoft Teams chats (one to one, group and meeting; not team channels). " +
			"Work or school accounts only; sign in first: agentd-watch login microsoft --teams. Fields: chat, chat_name, chat_type, from, message",
		Options: []watchext.Option{
			msgraph.AccountOption(),
			{Name: "chats", Help: "only these chat ids, comma separated (default: every chat)"},
		},
		Validate: func(o map[string]string) error {
			for _, c := range webapi.List(o["chats"]) {
				if !chatRe.MatchString(c) {
					return fmt.Errorf("bad chat id %q", c)
				}
			}
			return msgraph.CheckAccount(o["account"])
		},
		Access: func(o map[string]string) []string {
			which := "todos los chats"
			if o["chats"] != "" {
				which = "los chats " + o["chats"]
			}
			return []string{"leer los mensajes nuevos de " + which + " de Teams de " + msgraph.Who(o) + " (solo lectura)",
				"conectar con graph.microsoft.com y renovar su sesión de Microsoft"}
		},
		Poll: poll,
	})
}

var chatRe = regexp.MustCompile(`^19:[A-Za-z0-9._@-]+$`)

type state struct {
	Start time.Time `json:"start"` // first look: older messages are not news
	Last  time.Time `json:"last"`  // activity already listed
	// Owed are the listed chats not read yet: each look reads maxChats.
	Owed []owed `json:"owed,omitempty"`
}

type owed struct {
	ID    string    `json:"id"`
	Topic string    `json:"topic,omitempty"`
	Type  string    `json:"type,omitempty"`
	URL   string    `json:"url,omitempty"`
	From  time.Time `json:"from"` // read what came after
}

type chat struct {
	ID       string
	Topic    string
	ChatType string
	WebURL   string `json:"webUrl"`
	Preview  *struct {
		Created time.Time `json:"createdDateTime"`
	} `json:"lastMessagePreview"`
}

type message struct {
	ID       string
	Type     string     `json:"messageType"`
	Created  time.Time  `json:"createdDateTime"`
	Deleted  *time.Time `json:"deletedDateTime"`
	Subject  string
	From     *struct{ User, Application *identity }
	Body     struct{ ContentType, Content string }
	Attached []struct{ Name string } `json:"attachments"`
}

type identity struct{ ID, DisplayName string }

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	s, err := msgraph.Open(ctx, r.Dir, r.Options["account"])
	if err != nil {
		return watchext.Result{}, err
	}
	var st state
	if r.State == nil {
		st.Start = time.Now().UTC()
		st.Last = st.Start
	} else if err := json.Unmarshal(r.State, &st); err != nil {
		return watchext.Result{}, err
	}
	from := st.Last.Add(-overlap)
	if from.Before(st.Start) {
		from = st.Start
	}
	moved, err := active(ctx, s, from)
	if err != nil {
		if webapi.Status(err) == http.StatusForbidden {
			err = fmt.Errorf("%w (sign in with: agentd-watch login microsoft --teams)", err)
		}
		return watchext.Result{}, err
	}
	if only := webapi.List(r.Options["chats"]); len(only) > 0 {
		moved = slices.DeleteFunc(moved, func(c chat) bool { return !slices.Contains(only, c.ID) })
	}
	slices.Reverse(moved) // the oldest first
	for _, c := range moved {
		if c.Preview.Created.After(st.Last) {
			st.Last = c.Preview.Created
		}
		if !slices.ContainsFunc(st.Owed, func(o owed) bool { return o.ID == c.ID }) {
			st.Owed = append(st.Owed, owed{ID: c.ID, Topic: clip(c.Topic), Type: c.ChatType, URL: c.WebURL, From: from})
		}
	}
	if n := len(st.Owed) - maxOwed; n > 0 {
		r.Log.Warn("teams: too many chats with new messages, the oldest are skipped", "skipped", n)
		st.Owed = st.Owed[n:]
	}
	now := st.Owed[:min(len(st.Owed), maxChats)]
	st.Owed = st.Owed[len(now):]
	var out watchext.Result
	for _, c := range now {
		evs, err := messages(ctx, s, c)
		if err != nil {
			return watchext.Result{}, err
		}
		out.Events = append(out.Events, evs...)
	}
	slices.SortStableFunc(out.Events, func(a, b watchext.Event) int { return a.Time.Compare(b.Time) })
	out.State, err = json.Marshal(st)
	return out, err
}

// active lists the chats with a message after from, the newest first.
func active(ctx context.Context, s *msgraph.Session, from time.Time) ([]chat, error) {
	var out []chat
	next := "/me/chats?" + url.Values{"$expand": {"lastMessagePreview"}, "$orderby": {"lastMessagePreview/createdDateTime desc"}, "$top": {"50"}}.Encode()
	for range maxPages {
		var a struct {
			Value []chat
			Next  string `json:"@odata.nextLink"`
		}
		if err := s.Get(ctx, next, nil, &a); err != nil {
			return nil, err
		}
		for _, c := range a.Value {
			if c.Preview == nil {
				continue
			}
			if !c.Preview.Created.After(from) {
				return out, nil
			}
			out = append(out, c)
		}
		if next = a.Next; next == "" {
			break
		}
	}
	return out, nil
}

// messages reads what others wrote in a chat after c.From.
func messages(ctx context.Context, s *msgraph.Session, c owed) ([]watchext.Event, error) {
	var out []watchext.Event
	next := "/chats/" + url.PathEscape(c.ID) + "/messages?" + url.Values{"$top": {"50"}, "$orderby": {"lastModifiedDateTime desc"},
		"$filter": {"lastModifiedDateTime gt " + c.From.Format("2006-01-02T15:04:05.000Z")}}.Encode()
	for range maxPages {
		var a struct {
			Value []message
			Next  string `json:"@odata.nextLink"`
		}
		if err := s.Get(ctx, next, nil, &a); err != nil {
			return nil, err
		}
		for _, m := range a.Value {
			// An edit or a reaction brings old messages back.
			if m.Type != "message" || m.Deleted != nil || !m.Created.After(c.From) {
				continue
			}
			who := identity{DisplayName: "(unknown)"}
			if m.From != nil && m.From.User != nil {
				who = *m.From.User
			} else if m.From != nil && m.From.Application != nil {
				who = *m.From.Application
			}
			if who.ID != "" && who.ID == s.UserID() {
				continue
			}
			out = append(out, m.event(c, who.DisplayName))
		}
		if next = a.Next; next == "" {
			break
		}
	}
	return out, nil // past maxPages the older ones are left out: failing would do it forever
}

func (m message) event(c owed, who string) watchext.Event {
	text := m.Body.Content
	if m.Body.ContentType == "html" {
		text = webapi.Text(text)
	}
	if text == "" {
		text = "[no text: an attachment, an image or a card]"
		if len(m.Attached) > 0 && m.Attached[0].Name != "" {
			text = "[attachment: " + m.Attached[0].Name + "]"
		}
	}
	title := who + ":"
	if c.Topic != "" {
		title = who + " in " + c.Topic + ":"
	}
	return watchext.Event{Key: c.ID + "/" + m.ID, Time: m.Created, Title: title, Text: text, Link: c.URL,
		Fields: map[string]string{"chat": c.ID, "chat_name": c.Topic, "chat_type": c.Type, "from": who, "message": m.ID}}
}

func clip(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60])
	}
	return s
}
