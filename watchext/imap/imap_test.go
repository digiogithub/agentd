package imap

import (
	"context"
	"io"
	"log"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"

	"github.com/digiogithub/agentd/watchext"
)

func start(t *testing.T) (backend.Mailbox, map[string]string) {
	t.Helper()
	be := memory.New()
	u, err := be.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	box, err := u.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(be)
	s.AllowInsecureAuth = true
	s.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() { _ = s.Close() })
	o := map[string]string{"server": ln.Addr().String(), "user": "username", "password": "password", "mailbox": "INBOX", "tls": "off"}
	if err := validate(o); err != nil {
		t.Fatal(err)
	}
	return box, o
}

func deliver(t *testing.T, b backend.Mailbox, msg string) {
	t.Helper()
	if err := b.CreateMessage(nil, time.Now(), strings.NewReader(strings.ReplaceAll(msg, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
}

func TestPoll(t *testing.T) {
	box, o := start(t)
	look := func(st []byte) watchext.Result {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r, err := poll(ctx, watchext.Request{Options: o, State: st})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := look(nil)
	if len(r.Events) != 0 || r.State == nil {
		t.Fatalf("baseline = %+v", r)
	}
	if r = look(r.State); len(r.Events) != 0 {
		t.Fatalf("an old message was reported: %+v", r)
	}
	deliver(t, box, "From: =?utf-8?q?Jos=C3=A9?= <jose@example.com>\nTo: ops@example.com\nSubject: =?iso-8859-1?q?Ca=EDda?=\nMessage-ID: <x@y>\n"+
		"Content-Type: multipart/alternative; boundary=b\n\n--b\nContent-Type: text/html\n\n<b>no</b>\n--b\nContent-Type: text/plain; charset=iso-8859-1\nContent-Transfer-Encoding: quoted-printable\n\nel  servidor\ncay=F3\n--b--\n")
	deliver(t, box, "Subject: odd\nContent-Type: ;;;\n\nbody\n")
	r = look(r.State)
	if len(r.Events) != 2 {
		t.Fatalf("events = %+v", r.Events)
	}
	if e := r.Events[0]; e.Title != "José <jose@example.com>: Caída" || e.Text != "el servidor cayó" || e.Fields["message_id"] != "x@y" || e.Key == r.Events[1].Key {
		t.Fatalf("event = %+v", e)
	}
	if r = look(r.State); len(r.Events) != 0 {
		t.Fatalf("reported twice: %+v", r)
	}
	// Another numbering: start again instead of reporting everything.
	if r = look([]byte(`{"validity":99,"last":1}`)); len(r.Events) != 0 {
		t.Fatalf("after renumbering: %+v", r)
	}
	for _, m := range box.(*memory.Mailbox).Messages[1:] {
		for _, f := range m.Flags {
			if f == "\\Seen" {
				t.Fatal("a message was marked as read")
			}
		}
	}
	o["password"] = "wrong-one"
	if _, err := poll(context.Background(), watchext.Request{Options: o}); err == nil || strings.Contains(err.Error(), "wrong-one") {
		t.Fatalf("err = %v", err)
	}
}

func TestPollStopsWithItsContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // accepts and never answers
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, mode := range []string{"off", "tls"} {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		start := time.Now()
		_, err = poll(ctx, watchext.Request{Options: map[string]string{"server": ln.Addr().String(), "user": "u", "password": "p", "mailbox": "INBOX", "tls": mode}})
		cancel()
		if err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("%s: err = %v after %s", mode, err, time.Since(start))
		}
	}
}

func TestValidate(t *testing.T) {
	for _, o := range []map[string]string{{"server": "mail.example.com", "tls": "off"}, {"server": "", "tls": "tls"}, {"server": "a:b", "tls": "tls"}, {"server": "a", "tls": "x"}} {
		if validate(o) == nil {
			t.Errorf("%v accepted", o)
		}
	}
	if a := addr(map[string]string{"server": "mail.example.com", "tls": "tls"}); a != "mail.example.com:993" {
		t.Errorf("addr = %s", a)
	}
}
