// Package outlook is the outlook extension: new mail of Outlook.com and
// Microsoft 365, read with Microsoft Graph. Nothing is marked as read.
package outlook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/msgraph"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

const maxPages = 10 // of each look; the rest at the next one

func init() {
	watchext.Register(watchext.Extension{
		Name: "outlook",
		Summary: "New mail of Outlook.com or Microsoft 365: sender, subject and the start of the text; nothing is marked as read. " +
			"Sign in first: agentd-watch login microsoft. Fields: from, to, subject, importance, unread, attachments, id, conversation",
		Options: []watchext.Option{
			msgraph.AccountOption(),
			{Name: "folder", Help: "inbox, archive, junkemail, sentitems, or the name of a folder (top level or inside the inbox)", Default: "inbox"},
		},
		Validate: func(o map[string]string) error {
			if strings.TrimSpace(o["folder"]) == "" || len(o["folder"]) > 200 {
				return errors.New("bad folder")
			}
			return msgraph.CheckAccount(o["account"])
		},
		Access: func(o map[string]string) []string {
			return []string{"leer el correo nuevo de la carpeta " + o["folder"] + " de " + msgraph.Who(o) + " (solo lectura, sin marcarlo como leído)",
				"conectar con graph.microsoft.com y renovar su sesión de Microsoft"}
		},
		Poll: poll,
	})
}

// state is the link that gives what changed since the last look.
type state struct {
	Link  string    `json:"link"`
	Start time.Time `json:"start"` // first look: older mail is not news
	Last  time.Time `json:"last"`  // newest mail seen
}

type address struct {
	EmailAddress struct{ Name, Address string }
}

func (a address) String() string {
	e := a.EmailAddress
	if e.Name == "" || e.Name == e.Address {
		return e.Address
	}
	return e.Name + " <" + e.Address + ">"
}

type message struct {
	ID             string
	Subject        string
	BodyPreview    string
	From           address
	ToRecipients   []address
	Received       time.Time `json:"receivedDateTime"`
	WebLink        string
	Importance     string
	IsRead         bool
	IsDraft        bool
	HasAttachments bool
	ConversationID string          `json:"conversationId"`
	Removed        json.RawMessage `json:"@removed"`
}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	s, err := msgraph.Open(ctx, r.Dir, r.Options["account"])
	if err != nil {
		return watchext.Result{}, err
	}
	var st state
	if r.State == nil {
		st.Start = time.Now().UTC().Truncate(time.Second)
		st.Last = st.Start
	} else if err := json.Unmarshal(r.State, &st); err != nil {
		return watchext.Result{}, err
	}
	out, err := changes(ctx, s, r.Options["folder"], &st)
	if webapi.Status(err) == http.StatusGone { // the link expired: again from the last mail
		r.Log.Warn("outlook: the change link expired, starting again from the last message")
		st.Link = ""
		out, err = changes(ctx, s, r.Options["folder"], &st)
	}
	if err != nil {
		return watchext.Result{}, err
	}
	out.State, err = json.Marshal(st)
	return out, err
}

func changes(ctx context.Context, s *msgraph.Session, folder string, st *state) (watchext.Result, error) {
	var out watchext.Result
	if st.Link == "" {
		id, err := folderID(ctx, s, folder)
		if err != nil {
			return out, err
		}
		st.Link = "/me/mailFolders/" + url.PathEscape(id) + "/messages/delta?" + url.Values{"changeType": {"created"},
			"$select": {"subject,bodyPreview,from,toRecipients,receivedDateTime,webLink,importance,isRead,isDraft,hasAttachments,conversationId"},
			"$filter": {"receivedDateTime ge " + st.Last.Format(time.RFC3339)}}.Encode()
	}
	for range maxPages {
		var a struct {
			Value []message
			Next  string `json:"@odata.nextLink"`
			Delta string `json:"@odata.deltaLink"`
		}
		// Immutable ids: a message keeps its id when it is moved.
		if err := s.Get(ctx, st.Link, map[string]string{"Prefer": `IdType="ImmutableId", odata.maxpagesize=50`}, &a); err != nil {
			return out, err
		}
		for _, m := range a.Value {
			// Reads and removals come too, for messages older than the filter.
			if len(m.Removed) > 0 || m.IsDraft || m.Received.Before(st.Start) {
				continue
			}
			if m.Received.After(st.Last) {
				st.Last = m.Received
			}
			out.Events = append(out.Events, m.event())
		}
		switch {
		case a.Next != "":
			st.Link = a.Next
		case a.Delta != "":
			st.Link = a.Delta
			return sorted(out), nil
		default:
			return out, errors.New("microsoft graph: an answer without a link to go on")
		}
	}
	return sorted(out), nil
}

func sorted(r watchext.Result) watchext.Result {
	slices.SortStableFunc(r.Events, func(a, b watchext.Event) int { return a.Time.Compare(b.Time) })
	return r
}

func (m message) event() watchext.Event {
	to := make([]string, len(m.ToRecipients))
	for i, a := range m.ToRecipients {
		to[i] = a.String()
	}
	from := m.From.String()
	return watchext.Event{Key: m.ID, Time: m.Received, Title: from + ": " + m.Subject,
		Text: strings.Join(strings.Fields(m.BodyPreview), " "), Link: m.WebLink,
		Fields: map[string]string{"from": from, "to": strings.Join(to, ", "), "subject": m.Subject, "importance": m.Importance,
			"unread": strconv.FormatBool(!m.IsRead), "attachments": strconv.FormatBool(m.HasAttachments), "id": m.ID, "conversation": m.ConversationID}}
}

var wellKnown = []string{"inbox", "archive", "junkemail", "sentitems", "deleteditems"}

// folderID finds a folder by its well-known or its visible name.
func folderID(ctx context.Context, s *msgraph.Session, name string) (string, error) {
	name = strings.TrimSpace(name)
	if l := strings.ToLower(name); slices.Contains(wellKnown, l) {
		return l, nil
	}
	for _, from := range []string{"/me/mailFolders", "/me/mailFolders/inbox/childFolders"} {
		for next := from + "?$top=100&$select=id,displayName"; next != ""; {
			var a struct {
				Value []struct{ ID, DisplayName string }
				Next  string `json:"@odata.nextLink"`
			}
			if err := s.Get(ctx, next, nil, &a); err != nil {
				return "", err
			}
			for _, f := range a.Value {
				if strings.EqualFold(f.DisplayName, name) {
					return f.ID, nil
				}
			}
			next = a.Next
		}
	}
	return "", fmt.Errorf("no mail folder %q", name)
}
