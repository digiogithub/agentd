// Package telegram is the telegram extension: messages a Telegram bot gets.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/watchext"
)

const batch = 100

func init() {
	watchext.Register(watchext.Extension{
		Name: "telegram",
		Summary: "Messages sent to a Telegram bot (or to its groups and channels). Anyone can write to a bot: set chats. " +
			"Fields: chat_id, chat, from, from_id, message_id",
		Options: []watchext.Option{
			{Name: "token", Help: "bot token, from @BotFather", Required: true, Secret: true},
			{Name: "chats", Help: "only these chat ids, comma separated (default: every chat)"},
			{Name: "api", Help: "Bot API server", Default: "https://api.telegram.org"},
		},
		Validate: validate,
		Access: func(o map[string]string) []string {
			who := "de cualquier chat"
			if o["chats"] != "" {
				who = "de los chats " + o["chats"]
			}
			return []string{"conectar con " + o["api"] + " con el token del bot " + o["token"], "recibir (y marcar como recibidos) los mensajes " + who}
		},
		Poll: poll,
	})
}

func chats(o map[string]string) []string {
	return strings.FieldsFunc(o["chats"], func(r rune) bool { return r == ',' || r == ' ' })
}

func validate(o map[string]string) error {
	for _, c := range chats(o) {
		if _, err := strconv.ParseInt(c, 10, 64); err != nil {
			return fmt.Errorf("bad chat id %q", c)
		}
	}
	u, err := url.Parse(o["api"])
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return errors.New("api must be an https:// address (http only on this computer)")
	}
	return nil
}

type user struct {
	ID              int64
	Username, Title string
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
}

func (u user) name() string {
	switch {
	case u.Username != "":
		return "@" + u.Username
	case u.Title != "":
		return u.Title
	}
	return strings.TrimSpace(u.FirstName + " " + u.LastName)
}

type message struct {
	MessageID     int64 `json:"message_id"`
	Date          int64
	Text, Caption string
	From          user
	Chat          user
}

type update struct {
	UpdateID    int64    `json:"update_id"`
	Message     *message `json:"message"`
	ChannelPost *message `json:"channel_post"`
}

// poll asks for the updates after the stored one. Asking also tells Telegram
// that the earlier ones arrived, which holds: the state is stored with them.
func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	var last int64
	if r.State != nil {
		if err := json.Unmarshal(r.State, &last); err != nil {
			return watchext.Result{}, err
		}
	}
	q := url.Values{"limit": {strconv.Itoa(batch)}, "allowed_updates": {`["message","channel_post"]`}}
	if last > 0 {
		q.Set("offset", strconv.FormatInt(last+1, 10))
	}
	ups, err := getUpdates(ctx, r.Options["api"], r.Options["token"], q)
	if err != nil {
		return watchext.Result{}, err
	}
	only := chats(r.Options)
	var out watchext.Result
	for _, u := range ups {
		last = max(last, u.UpdateID)
		m := u.Message
		if m == nil {
			m = u.ChannelPost
		}
		if m == nil {
			continue
		}
		chat := strconv.FormatInt(m.Chat.ID, 10)
		if len(only) > 0 && !slices.Contains(only, chat) {
			continue
		}
		text := m.Text + m.Caption
		if text == "" {
			text = "[no text: a photo, sticker or other content]"
		}
		title := m.From.name()
		if m.From.ID == 0 {
			title = m.Chat.name()
		} else if m.Chat.ID != m.From.ID {
			title += " in " + m.Chat.name()
		}
		out.Events = append(out.Events, watchext.Event{Key: strconv.FormatInt(u.UpdateID, 10), Time: time.Unix(m.Date, 0), Title: title + ":", Text: text,
			Fields: map[string]string{"chat_id": chat, "chat": m.Chat.name(), "from": m.From.name(), "from_id": strconv.FormatInt(m.From.ID, 10),
				"message_id": strconv.FormatInt(m.MessageID, 10)}})
	}
	out.State, err = json.Marshal(last)
	return out, err
}

func getUpdates(ctx context.Context, api, token string, q url.Values) ([]update, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(api, "/")+"/bot"+url.PathEscape(token)+"/getUpdates?"+q.Encode(), nil)
	if err != nil {
		return nil, errors.New("telegram: bad address") // the error would carry the token
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL, which holds the token
		}
		return nil, fmt.Errorf("telegram: %w", err)
	}
	defer res.Body.Close()
	var a struct {
		OK          bool
		Description string
		Result      []update
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&a); err != nil {
		return nil, fmt.Errorf("telegram: unexpected answer (HTTP %d)", res.StatusCode)
	}
	if !a.OK {
		return nil, fmt.Errorf("telegram: HTTP %d: %s", res.StatusCode, a.Description)
	}
	return a.Result, nil
}
