// Package slack is the slack extension: new messages of Slack channels.
package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

const (
	maxPages = 10  // of 200 messages, for each channel
	maxNames = 400 // remembered
	newNames = 20  // asked at each look
)

var api = "https://slack.com/api/" // tests replace it

func init() {
	watchext.Register(watchext.Extension{
		Name: "slack",
		Summary: "New messages of Slack channels, private groups or direct messages (not the replies inside threads). Use the bot token of an " +
			"app internal to your workspace with the scopes channels:history (groups:history, im:history) and, for the names, users:read and channels:read; " +
			"invite the bot to each channel. Fields: channel, channel_name, from, from_id, bot, ts, thread",
		Options: []watchext.Option{
			{Name: "token", Help: "bot (xoxb-) or user (xoxp-) token", Required: true, Secret: true},
			{Name: "channels", Help: "channel ids, comma separated (C0123ABCD: in the channel's details)", Required: true},
		},
		Validate: func(o map[string]string) error {
			l := webapi.List(o["channels"])
			if len(l) == 0 || len(l) > 30 {
				return errors.New("channels needs 1 to 30 channel ids")
			}
			for _, c := range l {
				if !channelRe.MatchString(c) {
					return fmt.Errorf("bad channel id %q (it is like C0123ABCD, not a name)", c)
				}
			}
			return nil
		},
		Access: func(o map[string]string) []string {
			return []string{"conectar con slack.com con el token " + o["token"], "leer los mensajes nuevos de los canales " + o["channels"] + " (solo lectura)"}
		},
		Poll: poll,
	})
}

var channelRe = regexp.MustCompile(`^[CGD][A-Z0-9]{5,20}$`)

type state struct {
	Last  map[string]string `json:"last"` // ts of the last message, by channel
	Names map[string]string `json:"names,omitempty"`
}

type message struct {
	Type, Subtype, User, Username string
	BotID                         string `json:"bot_id"`
	Text, TS                      string
	ThreadTS                      string `json:"thread_ts"`
	Attachments                   []struct{ Fallback, Title, Text string }
	Files                         []struct{ Name string }
}

// kinds are the subtypes someone wrote; the others say who joined and so on.
var kinds = []string{"", "bot_message", "file_share", "me_message", "thread_broadcast"}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	st := state{}
	if r.State != nil {
		if err := json.Unmarshal(r.State, &st); err != nil {
			return watchext.Result{}, err
		}
	}
	if st.Last == nil {
		st.Last = map[string]string{}
	}
	if st.Names == nil || len(st.Names) > maxNames {
		st.Names = map[string]string{}
	}
	c := client{token: r.Options["token"], names: st.Names, ask: newNames}
	var out watchext.Result
	for i, ch := range webapi.List(r.Options["channels"]) {
		last, ok := st.Last[ch]
		if !ok {
			last = fmt.Sprintf("%d.000000", time.Now().Unix())
		}
		list, err := c.history(ctx, ch, last)
		if webapi.Status(err) == http.StatusTooManyRequests && i > 0 {
			r.Log.Warn("slack: rate limited, the other channels wait for the next look")
			break
		}
		if err != nil {
			return watchext.Result{}, fmt.Errorf("slack: channel %s: %w", ch, err)
		}
		for _, m := range list {
			last = m.TS
			if m.Type == "message" && slices.Contains(kinds, m.Subtype) {
				out.Events = append(out.Events, c.event(ctx, ch, m))
			}
		}
		st.Last[ch] = last
	}
	var err error
	out.State, err = json.Marshal(st)
	return out, err
}

type client struct {
	token string
	names map[string]string
	ask   int
}

func (c *client) call(ctx context.Context, method string, q url.Values, v any) error {
	b, err := webapi.Do(ctx, http.MethodGet, api+method+"?"+q.Encode(), map[string]string{"Authorization": "Bearer " + c.token}, nil)
	if err != nil {
		return err
	}
	var a struct {
		OK     bool
		Error  string
		Needed string
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return errors.New("unexpected answer")
	}
	if !a.OK {
		if a.Needed != "" {
			a.Error += ": the token needs the scope " + a.Needed
		}
		return errors.New(a.Error)
	}
	return json.Unmarshal(b, v)
}

// history lists the messages after oldest, the oldest first.
func (c *client) history(ctx context.Context, channel, oldest string) ([]message, error) {
	var out []message
	q := url.Values{"channel": {channel}, "oldest": {oldest}, "limit": {"200"}}
	for range maxPages {
		var a struct {
			Messages []message
			HasMore  bool `json:"has_more"`
			Meta     struct {
				Cursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.call(ctx, "conversations.history", q, &a); err != nil {
			return nil, err
		}
		out = append(out, a.Messages...)
		if !a.HasMore || a.Meta.Cursor == "" {
			break
		}
		q.Set("cursor", a.Meta.Cursor)
	}
	// Past maxPages the older ones are left out: failing would do it forever.
	slices.SortFunc(out, func(a, b message) int { return stamp(a.TS).Compare(stamp(b.TS)) })
	return out, nil
}

// stamp reads a ts: seconds, a dot and microseconds.
func stamp(ts string) time.Time {
	s, u, _ := strings.Cut(ts, ".")
	sec, _ := strconv.ParseInt(s, 10, 64)
	mic, _ := strconv.ParseInt(u, 10, 64)
	return time.Unix(sec, mic*1000)
}

// name finds the name of a user or a channel; without it (or the scope to
// ask) the id does.
func (c *client) name(ctx context.Context, id string) string {
	if n, ok := c.names[id]; ok {
		return n
	}
	if c.ask <= 0 {
		return id
	}
	c.ask--
	var a struct {
		User struct {
			Name     string
			RealName string `json:"real_name"`
			Profile  struct {
				Display string `json:"display_name"`
			}
		}
		Channel struct{ Name string }
	}
	method, arg := "users.info", "user"
	if channelRe.MatchString(id) {
		method, arg = "conversations.info", "channel"
	}
	if err := c.call(ctx, method, url.Values{arg: {id}}, &a); err != nil {
		return id // asked again at the next look
	}
	n := id
	for _, s := range []string{a.User.Profile.Display, a.User.RealName, a.User.Name, a.Channel.Name} {
		if s != "" {
			n = s
			break
		}
	}
	if len(n) > 80 {
		n = strings.ToValidUTF8(n[:80], "")
	}
	c.names[id] = n
	return n
}

func (c *client) event(ctx context.Context, channel string, m message) watchext.Event {
	from := m.Username
	if from == "" && m.User != "" {
		from = c.name(ctx, m.User)
	}
	if from == "" {
		from = m.BotID
	}
	chName := c.name(ctx, channel)
	text := m.Text
	for _, a := range m.Attachments { // alerts put everything here
		t := strings.TrimSpace(a.Title + "\n" + a.Text)
		if t == "" {
			t = a.Fallback
		}
		text = strings.TrimSpace(text + "\n" + t)
	}
	for _, f := range m.Files {
		text = strings.TrimSpace(text + "\n[file: " + f.Name + "]")
	}
	if text == "" {
		text = "[no text: blocks or other content]"
	}
	title := from + " in #" + chName + ":"
	if strings.HasPrefix(channel, "D") {
		title = from + ":"
	}
	return watchext.Event{Key: channel + "/" + m.TS, Time: stamp(m.TS), Title: title, Text: html.UnescapeString(text),
		Fields: map[string]string{"channel": channel, "channel_name": chName, "from": from, "from_id": m.User,
			"bot": strconv.FormatBool(m.BotID != ""), "ts": m.TS, "thread": m.ThreadTS}}
}
