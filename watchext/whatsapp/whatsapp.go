// Package whatsapp is the whatsapp extension: new messages of a WhatsApp
// account, read from the local copy the user's wacli CLI keeps.
//
// wacli is an unofficial client: WhatsApp may warn or ban the account.
package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

const (
	page      = 200 // changes of each request
	maxPages  = 20  // of each look
	maxEvents = 50  // of each look, about: each one takes a wacli run
)

func init() {
	watchext.Register(watchext.Extension{
		Name: "whatsapp",
		Summary: "New messages others send you on WhatsApp, from the local copy of the wacli CLI (an unofficial client: WhatsApp may ban the account). " +
			"It needs wacli sync --follow running. Fields: chat, chat_name, group, from, from_jid, media, id",
		Options: []watchext.Option{
			{Name: "chats", Help: "phone numbers or chat ids (wacli chats list), comma separated; all = every chat", Required: true},
			{Name: "account", Help: "wacli account (default: wacli's)"},
			{Name: "wacli", Help: "path of the wacli program", Default: "wacli"},
		},
		Validate: validate,
		Access: func(o map[string]string) []string {
			which := "los chats " + o["chats"]
			if o["chats"] == "all" {
				which = "TODOS los chats"
			}
			who := "la cuenta por defecto de wacli"
			if o["account"] != "" {
				who = "la cuenta " + o["account"] + " de wacli"
			}
			return []string{"leer los mensajes nuevos de " + which + " de WhatsApp con " + who,
				"ejecutar " + o["wacli"] + " --read-only (no envía nada ni marca como leído)"}
		},
		Poll: poll,
	})
}

var (
	phoneRe   = regexp.MustCompile(`^\+?[0-9]{6,15}$`)
	jidRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*@[a-z.]+$`)
	accountRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

func validate(o map[string]string) error {
	if o["chats"] != "all" {
		l := webapi.List(o["chats"])
		if len(l) == 0 {
			return errors.New("chats is empty")
		}
		for _, c := range l {
			if !phoneRe.MatchString(c) && !jidRe.MatchString(c) {
				return fmt.Errorf("bad chat %q: a phone number with its country code, or a chat id", c)
			}
		}
	}
	if a := o["account"]; a != "" && !accountRe.MatchString(a) {
		return errors.New("bad account")
	}
	if w := o["wacli"]; strings.Contains(w, "/") && !filepath.IsAbs(w) || strings.HasPrefix(w, "-") {
		return errors.New("wacli must be a program name or an absolute path")
	}
	return nil
}

// wanted tells the chats of the option.
func wanted(o map[string]string) func(jid string) bool {
	if o["chats"] == "all" { // statuses are not a chat
		return func(jid string) bool { return jid != "status@broadcast" }
	}
	var l []string
	for _, c := range webapi.List(o["chats"]) {
		if phoneRe.MatchString(c) {
			c = strings.TrimPrefix(c, "+") + "@s.whatsapp.net"
		}
		l = append(l, c)
	}
	return func(jid string) bool { return slices.Contains(l, jid) }
}

func wacli(ctx context.Context, o map[string]string, v any, args ...string) error {
	argv := []string{o["wacli"], "--read-only", "--json"}
	if o["account"] != "" {
		argv = append(argv, "--account", o["account"])
	}
	b, err := watchext.Output(ctx, append(argv, args...)...)
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w (install it from github.com/openclaw/wacli and run: wacli auth)", err)
	}
	if err != nil {
		// Its errors are JSON too.
		var a struct{ Error string }
		if i := strings.Index(err.Error(), "{"); i >= 0 && json.Unmarshal([]byte(err.Error()[i:]), &a) == nil && a.Error != "" {
			return errors.New("wacli: " + a.Error)
		}
		return err
	}
	a := struct {
		Success bool
		Data    any
	}{Data: v}
	if err := json.Unmarshal(b, &a); err != nil || !a.Success {
		return errors.New("wacli: unexpected answer")
	}
	return nil
}

type state struct {
	Checkpoint string    `json:"checkpoint"`
	Start      time.Time `json:"start"` // first look: older messages are not news
}

type changes struct {
	Changes []struct {
		Operation   string
		ChatJID     string    `json:"chat_jid"`
		MsgID       string    `json:"msg_id"`
		MessageTime time.Time `json:"message_time"`
	}
	HasMore bool   `json:"has_more"`
	Next    string `json:"next_checkpoint"`
}

type message struct {
	ChatJID, ChatName               string
	MsgID                           string
	SenderJID, SenderName           string
	Timestamp                       time.Time
	FromMe                          bool
	Text, DisplayText, MediaCaption string
	MediaType, Filename             string
	ReactionToID                    string
	Revoked, DeletedForMe           bool
	DeletedAt                       *time.Time `json:"deleted_at"`
}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	o := r.Options
	// Without a live sync the local copy is just old: silence would lie.
	if err := wacli(ctx, o, new(json.RawMessage), "sync", "health"); err != nil {
		if errors.Is(err, exec.ErrNotFound) || ctx.Err() != nil {
			return watchext.Result{}, err
		}
		return watchext.Result{}, fmt.Errorf("wacli is not receiving messages, is wacli sync --follow running? %w", err)
	}
	var st state
	var out watchext.Result
	if r.State != nil {
		if err := json.Unmarshal(r.State, &st); err != nil {
			return out, err
		}
	}
	if st.Checkpoint == "" {
		return restart(ctx, o, state{Start: time.Now().UTC().Truncate(time.Second)}, out)
	}
	want, seen := wanted(o), map[string]bool{}
	for range maxPages {
		var p changes
		if err := wacli(ctx, o, &p, "messages", "changes", "--since", st.Checkpoint, "--limit", strconv.Itoa(page)); err != nil {
			if s := err.Error(); strings.Contains(s, "expired checkpoint") || strings.Contains(s, "belongs to another store") {
				out.Events = append(out.Events, watchext.Event{Title: "whatsapp:",
					Text: "[some messages may be missing: wacli no longer has the changes since the last look]"})
				return restart(ctx, o, st, out)
			}
			return watchext.Result{}, err
		}
		if p.Next == "" {
			return watchext.Result{}, errors.New("wacli: an answer without a checkpoint")
		}
		for _, c := range p.Changes {
			k := c.ChatJID + "/" + c.MsgID
			// An upsert is a new message, or an old one synced, edited or delivered.
			if c.Operation != "upsert" || seen[k] || !want(c.ChatJID) || c.MessageTime.Before(st.Start) {
				continue
			}
			seen[k] = true
			var m message
			if err := wacli(ctx, o, &m, "messages", "show", "--chat", c.ChatJID, "--id", c.MsgID); err != nil {
				if ctx.Err() != nil {
					return watchext.Result{}, ctx.Err()
				}
				// Failing would stop here at every look: say it and go on.
				m = message{ChatJID: c.ChatJID, MsgID: c.MsgID, SenderName: "(unknown)", Timestamp: c.MessageTime, Text: "[the message could not be read]"}
			}
			if m.FromMe || m.Revoked || m.DeletedForMe || m.DeletedAt != nil || m.ReactionToID != "" {
				continue
			}
			out.Events = append(out.Events, m.event(k))
		}
		st.Checkpoint = p.Next
		if !p.HasMore || len(out.Events) >= maxEvents {
			break
		}
	}
	var err error
	out.State, err = json.Marshal(st)
	return out, err
}

// restart goes on from now.
func restart(ctx context.Context, o map[string]string, st state, out watchext.Result) (watchext.Result, error) {
	var p changes
	err := wacli(ctx, o, &p, "messages", "changes", "--checkpoint")
	if err == nil && p.Next == "" {
		err = errors.New("wacli: an answer without a checkpoint")
	}
	if err != nil {
		return watchext.Result{}, err
	}
	st.Checkpoint = p.Next
	out.State, err = json.Marshal(st)
	return out, err
}

func (m message) event(key string) watchext.Event {
	first := func(l ...string) string {
		for _, s := range l {
			if strings.TrimSpace(s) != "" {
				return s
			}
		}
		return ""
	}
	who := first(m.SenderName, m.SenderJID, m.ChatName, m.ChatJID)
	group := strings.HasSuffix(m.ChatJID, "@g.us")
	title := who + ":"
	if group {
		title = who + " in " + first(m.ChatName, m.ChatJID) + ":"
	}
	text := first(m.Text, m.MediaCaption, m.DisplayText)
	if m.MediaType != "" {
		text = strings.TrimSpace("[" + strings.TrimSpace(m.MediaType+" "+m.Filename) + "] " + first(m.Text, m.MediaCaption))
	}
	if text == "" {
		text = "[no text: a sticker, a contact or other content]"
	}
	return watchext.Event{Key: key, Time: m.Timestamp, Title: title, Text: text,
		Fields: map[string]string{"chat": m.ChatJID, "chat_name": m.ChatName, "group": strconv.FormatBool(group), "from": who,
			"from_jid": m.SenderJID, "media": m.MediaType, "id": m.MsgID}}
}
