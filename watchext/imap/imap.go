// Package imap is the imap extension: new messages of a mailbox of any mail
// server. It opens the mailbox read-only: nothing is marked as read.
package imap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	goimap "github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	_ "github.com/emersion/go-message/charset" // text in any charset
	"github.com/emersion/go-message/mail"

	"github.com/digiogithub/agentd/watchext"
)

const (
	batch   = 50
	maxMail = 64 << 10 // read of each message
	maxText = 1500
)

func init() {
	watchext.Register(watchext.Extension{
		Name:    "imap",
		Summary: "New mail of an IMAP mailbox (Microsoft accounts need outlook): sender, subject and the start of the text; nothing is marked as read. Fields: from, to, subject, uid, message_id",
		Options: []watchext.Option{
			{Name: "server", Help: "HOST or HOST:PORT (default port 993)", Required: true},
			{Name: "user", Required: true},
			{Name: "password", Required: true, Secret: true},
			{Name: "mailbox", Default: "INBOX"},
			{Name: "tls", Help: "tls, starttls, or off (only on this computer)", Default: "tls"},
		},
		Validate: validate,
		Access: func(o map[string]string) []string {
			return []string{fmt.Sprintf("conectar con %s (%s) como %s, contraseña %s", addr(o), o["tls"], o["user"], o["password"]),
				"leer los mensajes nuevos de " + o["mailbox"] + " sin marcarlos como leídos"}
		},
		Poll: poll,
	})
}

func addr(o map[string]string) string {
	if _, _, err := net.SplitHostPort(o["server"]); err == nil {
		return o["server"]
	}
	port := "993"
	if o["tls"] != "tls" {
		port = "143"
	}
	return net.JoinHostPort(strings.Trim(o["server"], "[]"), port)
}

func validate(o map[string]string) error {
	h, p, err := net.SplitHostPort(addr(o))
	if err != nil || h == "" || strings.ContainsAny(h, "/@ ") {
		return errors.New("server must be HOST or HOST:PORT")
	}
	if _, err := strconv.ParseUint(p, 10, 16); err != nil {
		return errors.New("bad port")
	}
	switch o["tls"] {
	case "tls", "starttls":
	case "off":
		if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("tls off sends the password in clear: only for a server on this computer")
		}
	default:
		return errors.New("tls must be tls, starttls or off")
	}
	return nil
}

// state is the last message seen; another validity means the server renumbered.
type state struct {
	Validity uint32 `json:"validity"`
	Last     uint32 `json:"last"`
}

// dialer's connections end with ctx.
type dialer struct {
	ctx context.Context
	net.Dialer
}

func (d dialer) Dial(network, addr string) (net.Conn, error) {
	c, err := d.DialContext(d.ctx, network, addr)
	if err == nil {
		// The library waits for the greeting and the TLS handshake with no limit.
		context.AfterFunc(d.ctx, func() { _ = c.Close() })
	}
	return c, err
}

func dial(ctx context.Context, o map[string]string) (*client.Client, error) {
	a := addr(o)
	host, _, _ := net.SplitHostPort(a)
	conf := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if o["tls"] == "tls" {
		return client.DialWithDialerTLS(dialer{ctx: ctx}, a, conf)
	}
	c, err := client.DialWithDialer(dialer{ctx: ctx}, a)
	if err == nil && o["tls"] == "starttls" {
		if err = c.StartTLS(conf); err != nil {
			_ = c.Terminate()
		}
	}
	return c, err
}

func poll(ctx context.Context, r watchext.Request) (watchext.Result, error) {
	fail := func(what string, err error) (watchext.Result, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return watchext.Result{}, fmt.Errorf("imap: %s: %w", what, err)
	}
	o := r.Options
	c, err := dial(ctx, o)
	if err != nil {
		return fail("connect", err)
	}
	c.ErrorLog = log.New(io.Discard, "", 0)
	defer func() { _ = c.Logout() }()
	if d, ok := ctx.Deadline(); ok {
		c.Timeout = time.Until(d)
	}
	if err := c.Login(o["user"], o["password"]); err != nil {
		return fail("login", err)
	}
	box, err := c.Select(o["mailbox"], true)
	if err != nil {
		return fail("open "+o["mailbox"], err)
	}
	var st state
	if r.State != nil {
		if err := json.Unmarshal(r.State, &st); err != nil {
			return fail("state", err)
		}
	}
	var out watchext.Result
	if r.State == nil || st.Validity != box.UidValidity {
		// Start (again) from what is there now.
		st = state{Validity: box.UidValidity, Last: max(box.UidNext, 1) - 1}
		out.State, err = json.Marshal(st)
		return out, err
	}
	crit := goimap.NewSearchCriteria()
	crit.Uid = new(goimap.SeqSet)
	crit.Uid.AddRange(st.Last+1, 0) // to the last one
	uids, err := c.UidSearch(crit)
	if err != nil {
		return fail("search", err)
	}
	// "n:*" always holds the last message, also when it is older than n.
	uids = slices.DeleteFunc(uids, func(u uint32) bool { return u <= st.Last })
	slices.Sort(uids)
	if len(uids) > batch {
		uids = uids[:batch] // the rest at the next look
	}
	if len(uids) > 0 {
		set := new(goimap.SeqSet)
		set.AddNum(uids...)
		sec := &goimap.BodySectionName{Peek: true, Partial: []int{0, maxMail}}
		ch, done := make(chan *goimap.Message, batch), make(chan error, 1)
		go func() {
			done <- c.UidFetch(set, []goimap.FetchItem{goimap.FetchUid, goimap.FetchInternalDate, sec.FetchItem()}, ch)
		}()
		for m := range ch {
			ev := event(m, sec)
			ev.Key = fmt.Sprintf("%d/%d", st.Validity, m.Uid)
			out.Events = append(out.Events, ev)
		}
		if err := <-done; err != nil {
			return fail("fetch", err)
		}
		slices.SortFunc(out.Events, func(a, b watchext.Event) int { return a.Time.Compare(b.Time) })
		st.Last = uids[len(uids)-1]
	}
	out.State, err = json.Marshal(st)
	return out, err
}

// event reads what it can: a message cut at maxMail or malformed still counts.
func event(m *goimap.Message, sec *goimap.BodySectionName) watchext.Event {
	ev := watchext.Event{Time: m.InternalDate, Title: "(unreadable message)", Fields: map[string]string{"uid": strconv.FormatUint(uint64(m.Uid), 10)}}
	body := m.GetBody(sec)
	if body == nil {
		return ev
	}
	b, _ := io.ReadAll(io.LimitReader(body, maxMail))
	mr, err := mail.CreateReader(bytes.NewReader(b))
	if err != nil && mr == nil {
		return ev
	}
	defer mr.Close()
	addrs := func(h string) string {
		l, err := mr.Header.AddressList(h)
		if err != nil || len(l) == 0 {
			return strings.TrimSpace(mr.Header.Get(h))
		}
		out := make([]string, len(l))
		for i, a := range l {
			out[i] = strings.TrimSpace(a.Name + " <" + a.Address + ">")
		}
		return strings.Join(out, ", ")
	}
	subj, err := mr.Header.Subject()
	if err != nil {
		subj = mr.Header.Get("Subject")
	}
	from := addrs("From")
	id, _ := mr.Header.MessageID()
	ev.Title = from + ": " + subj
	for k, v := range map[string]string{"from": from, "to": addrs("To"), "subject": subj, "message_id": id} {
		ev.Fields[k] = v
	}
	for {
		p, err := mr.NextPart()
		if p == nil || err != nil && !errors.Is(err, io.EOF) && p.Body == nil {
			return ev
		}
		h, ok := p.Header.(*mail.InlineHeader)
		if !ok {
			continue
		}
		if t, _, _ := h.ContentType(); t != "text/plain" && t != "" {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(p.Body, maxText))
		ev.Text = strings.Join(strings.Fields(strings.ToValidUTF8(string(b), "")), " ")
		return ev
	}
}
