// Package googlechat is the google-chat extension: new Google Chat messages,
// read with the user's gwork CLI.
package googlechat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/gwork"
)

const (
	maxMessages = 200
	maxSpaces   = 20              // checked at each look
	overlap     = 5 * time.Minute // messages can show up late
)

func init() {
	watchext.Register(watchext.Extension{
		Name:    "google-chat",
		Summary: "New Google Chat messages, through the user's gwork login. Fields: space, space_name, sender, message, thread",
		Options: append([]watchext.Option{
			{Name: "mode", Help: "unread: what you have not read yet; all: every message of space, also yours", Default: "unread"},
			{Name: "space", Help: "only these spaces, comma separated (spaces/XXX or XXX)"},
			{Name: "type", Help: "only space, group or dm (mode unread)"},
			{Name: "section", Help: "only the spaces of this sidebar section (mode unread)"},
		}, gwork.Options()...),
		Validate: validate,
		Access: func(o map[string]string) []string {
			what := "leer los mensajes sin leer de Google Chat"
			if o["mode"] == "all" {
				what = "leer todos los mensajes de Google Chat"
			}
			if o["space"] != "" {
				what += " de " + o["space"]
			}
			return []string{what + " con " + gwork.Who(o), "ejecutar " + o["gwork"] + " chat (solo lectura)"}
		},
		Poll: poll,
	})
}

var spaceRe = regexp.MustCompile(`^(spaces/)?[A-Za-z0-9_][A-Za-z0-9_-]*$`)

func spaces(o map[string]string) []string {
	return strings.FieldsFunc(o["space"], func(r rune) bool { return r == ',' || r == ' ' })
}

func validate(o map[string]string) error {
	for _, s := range spaces(o) {
		if !spaceRe.MatchString(s) {
			return fmt.Errorf("bad space %q", s)
		}
	}
	switch o["mode"] {
	case "unread":
	case "all":
		if len(spaces(o)) == 0 || o["type"] != "" || o["section"] != "" {
			return errors.New("mode all needs space, and takes no type or section")
		}
	default:
		return errors.New("mode must be unread or all")
	}
	switch o["type"] {
	case "", "space", "group", "dm":
	default:
		return errors.New("type must be space, group or dm")
	}
	if strings.HasPrefix(o["section"], "-") {
		return errors.New("bad section")
	}
	return gwork.Validate(o)
}

type message struct {
	Name       string
	Space      string
	Thread     string
	CreateTime time.Time `json:"create_time"`
	Text       string
	Sender     struct {
		Name        string
		DisplayName string `json:"display_name"`
	}
}

func (m message) event(spaceName, link string) watchext.Event {
	who := m.Sender.DisplayName
	if who == "" {
		who = m.Sender.Name
	}
	title := who + ":"
	if spaceName != "" {
		title = who + " in " + spaceName + ":"
	}
	text := m.Text
	if text == "" {
		text = "[no text: an attachment or a card]"
	}
	return watchext.Event{Key: m.Name, Time: m.CreateTime, Title: title, Text: text, Link: link,
		Fields: map[string]string{"space": m.Space, "space_name": spaceName, "sender": who, "message": m.Name, "thread": m.Thread}}
}

// unreadState is how far the unread messages were read.
type unreadState struct {
	Start time.Time `json:"start"` // first look: older messages are not news
	Last  time.Time `json:"last"`  // activity of the spaces already checked
}

type space struct {
	Name           string
	LastActiveTime time.Time `json:"last_active_time"`
}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	if r.Options["mode"] == "all" {
		return pollAll(ctx, r)
	}
	var st unreadState
	if r.State != nil {
		if err := json.Unmarshal(r.State, &st); err != nil {
			return watchext.Result{}, err
		}
	} else {
		st.Start = time.Now().UTC()
		st.Last = st.Start
	}
	check := spaces(r.Options)
	if len(check) == 0 {
		// Reading the position of every space takes a request for each (a
		// minute for a hundred): list them, and check the ones that moved.
		args := []string{"chat", "spaces", "--max", "1000"}
		for _, k := range []string{"type", "section"} {
			if v := r.Options[k]; v != "" {
				args = append(args, "--"+k, v)
			}
		}
		var list []space
		if err := gwork.JSON(ctx, r.Options, &list, args...); err != nil {
			return watchext.Result{}, err
		}
		from := st.Last.Add(-overlap)
		list = slices.DeleteFunc(list, func(s space) bool { return !s.LastActiveTime.After(from) || !s.LastActiveTime.After(st.Start) })
		slices.SortFunc(list, func(a, b space) int { return a.LastActiveTime.Compare(b.LastActiveTime) })
		if len(list) > maxSpaces {
			list = list[:maxSpaces] // the rest at the next look
			if last := list[maxSpaces-1].LastActiveTime.Add(overlap); last.After(st.Last) {
				st.Last = last
			}
		} else if len(list) > 0 && list[len(list)-1].LastActiveTime.After(st.Last) {
			st.Last = list[len(list)-1].LastActiveTime
		}
		for _, s := range list {
			check = append(check, s.Name)
		}
	}
	var out watchext.Result
	if len(check) > 0 {
		var err error
		if out.Events, err = unread(ctx, r, check, st.Start); err != nil {
			return watchext.Result{}, err
		}
	}
	var err error
	out.State, err = json.Marshal(st)
	return out, err
}

// unread lists the unread messages of some spaces newer than start.
func unread(ctx context.Context, r watchext.Request, check []string, start time.Time) ([]watchext.Event, error) {
	args := []string{"chat", "unread", "--max-per-space", "100"}
	for _, s := range check {
		args = append(args, "--space", s)
	}
	var a struct {
		Spaces []struct {
			Space struct {
				Name        string
				DisplayName string `json:"display_name"`
				URI         string
			}
			Messages []message
		}
		FailedSpaces []struct{ Space, Error string } `json:"failed_spaces"`
	}
	if err := gwork.JSON(ctx, r.Options, &a, args...); err != nil {
		return nil, err
	}
	if len(a.FailedSpaces) > 0 { // fail the look: skipping one would lose its messages
		return nil, fmt.Errorf("%d spaces could not be read, e.g. %s: %s", len(a.FailedSpaces), a.FailedSpaces[0].Space, a.FailedSpaces[0].Error)
	}
	var out []watchext.Event
	for _, s := range a.Spaces {
		for _, m := range s.Messages {
			if !m.CreateTime.IsZero() && m.CreateTime.Before(start) {
				continue
			}
			if m.Space == "" {
				m.Space = s.Space.Name
			}
			out = append(out, m.event(s.Space.DisplayName, s.Space.URI))
		}
	}
	return out, nil
}

// pollAll lists each space since the last look; state is that time by space.
func pollAll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	since := map[string]time.Time{}
	if r.State != nil {
		if err := json.Unmarshal(r.State, &since); err != nil {
			return watchext.Result{}, err
		}
	}
	var out watchext.Result
	next := map[string]time.Time{}
	for _, s := range spaces(r.Options) {
		start := time.Now().Add(-overlap).UTC()
		from, ok := since[s]
		if !ok {
			from = start
		}
		var list []message
		if err := gwork.JSON(ctx, r.Options, &list, "chat", "messages", s, "--order", "asc", "--max", fmt.Sprint(maxMessages),
			"--since", from.Format(time.RFC3339)); err != nil {
			return watchext.Result{}, err
		}
		for _, m := range list {
			if m.Space == "" {
				m.Space = s
			}
			out.Events = append(out.Events, m.event("", ""))
		}
		next[s] = start
		if len(list) >= maxMessages { // more to come: go on from the last one
			if last := list[len(list)-1].CreateTime; last.After(from) {
				next[s] = last
			}
		}
	}
	var err error
	out.State, err = json.Marshal(next)
	return out, err
}
