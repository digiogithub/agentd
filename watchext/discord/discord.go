// Package discord is the discord extension: new messages of Discord channels.
package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

const maxPages = 5 // of 100 messages, for each channel; the rest at the next look

var api = "https://discord.com/api/v10" // tests replace it

func init() {
	watchext.Register(watchext.Extension{
		Name: "discord",
		Summary: "New messages of Discord channels or threads a bot can see (View Channel, Read Message History). Turn on Message Content Intent " +
			"in the bot's settings or the text comes empty. Fields: channel, channel_name, from, from_id, bot, id",
		Options: []watchext.Option{
			{Name: "token", Help: "bot token, from the Discord developer portal", Required: true, Secret: true},
			{Name: "channels", Help: "channel ids, comma separated (Copy Channel ID, in developer mode)", Required: true},
		},
		Validate: func(o map[string]string) error {
			l := webapi.List(o["channels"])
			if len(l) == 0 || len(l) > 30 {
				return errors.New("channels needs 1 to 30 channel ids")
			}
			for _, c := range l {
				if !idRe.MatchString(c) {
					return fmt.Errorf("bad channel id %q (it is a long number)", c)
				}
			}
			return nil
		},
		Access: func(o map[string]string) []string {
			return []string{"conectar con discord.com con el token del bot " + o["token"], "leer los mensajes nuevos de los canales " + o["channels"] + " (solo lectura)"}
		},
		Poll: poll,
	})
}

var idRe = regexp.MustCompile(`^[0-9]{15,20}$`)

type channel struct {
	Last  string `json:"last"` // id of the last message
	Name  string `json:"name"`
	Guild string `json:"guild_id"`
}

type message struct {
	ID        string
	Type      int
	Content   string
	Timestamp time.Time
	Author    struct {
		ID, Username string
		GlobalName   string `json:"global_name"`
		Bot          bool
	}
	Embeds      []struct{ Title, Description string }
	Attachments []struct{ Filename string }
}

// kinds are the types someone wrote: a message, a reply and command answers.
var kinds = []int{0, 19, 20, 23}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	st := map[string]channel{}
	if r.State != nil {
		if err := json.Unmarshal(r.State, &st); err != nil {
			return watchext.Result{}, err
		}
	}
	var out watchext.Result
	for i, id := range webapi.List(r.Options["channels"]) {
		c, ok := st[id]
		evs, err := read(ctx, r.Options["token"], id, &c, ok)
		if webapi.Status(err) == http.StatusTooManyRequests && i > 0 {
			r.Log.Warn("discord: rate limited, the other channels wait for the next look")
			break
		}
		if err != nil {
			return watchext.Result{}, fmt.Errorf("discord: channel %s: %w", id, err)
		}
		out.Events = append(out.Events, evs...)
		st[id] = c
	}
	var err error
	out.State, err = json.Marshal(st)
	return out, err
}

// read lists the messages after c.Last; the first time it only finds the last.
func read(ctx context.Context, token, id string, c *channel, known bool) ([]watchext.Event, error) {
	if !known {
		if err := get(ctx, token, "/channels/"+id, c); err != nil {
			return nil, err
		}
		var l []message
		if err := get(ctx, token, "/channels/"+id+"/messages?limit=1", &l); err != nil {
			return nil, err
		}
		c.Last = "0"
		if len(l) > 0 {
			c.Last = l[0].ID
		}
		return nil, nil
	}
	var out []watchext.Event
	for range maxPages {
		var l []message
		if err := get(ctx, token, "/channels/"+id+"/messages?limit=100&after="+c.Last, &l); err != nil {
			return nil, err
		}
		slices.SortFunc(l, func(a, b message) int { return order(a.ID, b.ID) })
		for _, m := range l {
			if order(m.ID, c.Last) <= 0 {
				continue
			}
			c.Last = m.ID
			if slices.Contains(kinds, m.Type) {
				out = append(out, m.event(id, *c))
			}
		}
		if len(l) < 100 {
			break
		}
	}
	return out, nil
}

// order compares ids, which are numbers that grow with time.
func order(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

func get(ctx context.Context, token, path string, v any) error {
	b, err := webapi.Do(ctx, http.MethodGet, api+path, map[string]string{"Authorization": "Bot " + token,
		"User-Agent": "DiscordBot (https://github.com/digiogithub/agentd, 1)"}, nil)
	var e *webapi.Error
	if errors.As(err, &e) {
		var a struct{ Message string }
		if json.Unmarshal(e.Body, &a) == nil && a.Message != "" {
			return fmt.Errorf("%w: %s", err, a.Message)
		}
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("unexpected answer")
	}
	return nil
}

func (m message) event(id string, c channel) watchext.Event {
	from := m.Author.GlobalName
	if from == "" {
		from = m.Author.Username
	}
	text := m.Content
	for _, e := range m.Embeds {
		text = strings.TrimSpace(text + "\n" + strings.TrimSpace(e.Title+"\n"+e.Description))
	}
	for _, a := range m.Attachments {
		text = strings.TrimSpace(text + "\n[file: " + a.Filename + "]")
	}
	if text == "" {
		text = "[no text: a sticker, or the bot lacks the Message Content Intent]"
	}
	title, guild := from+":", c.Guild
	if c.Name != "" {
		title = from + " in #" + c.Name + ":"
	}
	if guild == "" {
		guild = "@me"
	}
	return watchext.Event{Key: m.ID, Time: m.Timestamp, Title: title, Text: text, Link: "https://discord.com/channels/" + guild + "/" + id + "/" + m.ID,
		Fields: map[string]string{"channel": id, "channel_name": c.Name, "from": from, "from_id": m.Author.ID, "bot": strconv.FormatBool(m.Author.Bot), "id": m.ID}}
}
