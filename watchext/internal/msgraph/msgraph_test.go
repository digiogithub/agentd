package msgraph

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const client = "11111111-2222-3333-4444-555555555555"

// server is a fake tenant: refresh tokens rotate, access tokens are a-1, a-2...
type server struct {
	n         int
	challenge string
	pending   int
	reject    bool
	last      url.Values
}

func (s *server) start(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /common/oauth2/v2.0/devicecode", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"device_code":"dc","user_code":"ABCD","verification_uri":"https://example.com/device","expires_in":60,"interval":0}`)
	})
	mux.HandleFunc("POST /common/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.last = r.PostForm
		fail := func(code string) {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":%q,"error_description":"AADSTS1: no.\r\nTrace ID: x"}`, code)
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if r.PostForm.Get("code") != "good" || base64.RawURLEncoding.EncodeToString(sum[:]) != s.challenge {
				fail("invalid_grant")
				return
			}
		case "refresh_token":
			if s.reject || r.PostForm.Get("refresh_token") != fmt.Sprintf("r-%d", s.n) {
				fail("invalid_grant")
				return
			}
		default:
			if s.pending > 0 {
				s.pending--
				fail("authorization_pending")
				return
			}
		}
		s.n++
		id := base64.RawURLEncoding.EncodeToString([]byte(`{"preferred_username":"Ana@Example.com","oid":"u1"}`))
		fmt.Fprintf(w, `{"access_token":"a-%d","refresh_token":"r-%d","id_token":"h.%s.s","expires_in":3600}`, s.n, s.n, id)
	})
	mux.HandleFunc("GET /graph/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer a-%d", s.n) {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	})
	mux.HandleFunc("GET /graph/no", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		fmt.Fprint(w, `{"error":{"code":"Forbidden","message":"Missing scope\nmore"}}`)
	})
	srv := httptest.NewServer(mux)
	a, g := Authority, Graph
	Authority, Graph = srv.URL, srv.URL+"/graph"
	t.Cleanup(func() { srv.Close(); Authority, Graph = a, g })
}

func TestBrowserSignIn(t *testing.T) {
	s := &server{}
	s.start(t)
	dir := t.TempDir() + "/credentials"
	open := func(addr string) error {
		u, _ := url.Parse(addr)
		q := u.Query()
		s.challenge = q.Get("code_challenge")
		if q.Get("scope") != "openid profile offline_access Mail.Read Chat.Read" || q.Get("code_challenge_method") != "S256" {
			t.Errorf("query = %v", q)
		}
		back := strings.Replace(q.Get("redirect_uri"), "localhost", "127.0.0.1", 1)
		res, err := http.Get(back + "/?code=evil&state=other") // a forged answer is ignored
		if err != nil || res.StatusCode != 404 {
			t.Errorf("forged: %v %v", res, err)
		}
		res, err = http.Get(back + "/?code=good&state=" + url.QueryEscape(q.Get("state")))
		if err != nil || res.StatusCode != 200 {
			t.Errorf("answer: %v %v", res, err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	acc, err := SignIn(ctx, dir, Login{Client: client, Teams: true, Open: open, Out: io.Discard})
	if err != nil || acc != "ana@example.com" {
		t.Fatal(acc, err)
	}
	fi, err := os.Stat(file(dir, acc))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	se, err := Open(ctx, dir, "")
	if err != nil || se.UserID() != "u1" || s.n != 1 {
		t.Fatalf("%v %+v n=%d", err, se, s.n)
	}
	// A refused token is renewed once, and the new refresh token is stored.
	s.n = 1
	se.cred.Access = "old"
	c, _ := load(dir, acc)
	c.Access = "old"
	if err := save(dir, c); err != nil {
		t.Fatal(err)
	}
	var v struct{ OK bool }
	if err := se.Get(ctx, "/me", nil, &v); err != nil || !v.OK {
		t.Fatal(err)
	}
	if c, _ := load(dir, acc); c.Refresh != "r-2" || c.Access != "a-2" {
		t.Fatalf("stored %+v", c)
	}
	if err := se.Get(ctx, "/no", nil, &v); err == nil || !strings.HasSuffix(err.Error(), "HTTP 403: Forbidden Missing scope") {
		t.Fatalf("err = %v", err)
	}
	if err := se.Get(ctx, "https://evil.example.com/x", nil, &v); err == nil || !strings.Contains(err.Error(), "unexpected address") {
		t.Fatalf("err = %v", err)
	}
	// A session that ended says how to go on, without secrets.
	s.reject = true
	c, _ = load(dir, acc)
	c.Expires = time.Now()
	_ = save(dir, c)
	if _, err := Open(ctx, dir, acc); err == nil || !strings.Contains(err.Error(), "login microsoft") || strings.Contains(err.Error(), "r-2") {
		t.Fatalf("err = %v", err)
	}
	if err := Remove(dir, acc); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, dir, ""); err == nil || !strings.Contains(err.Error(), "no Microsoft account") {
		t.Fatalf("err = %v", err)
	}
}

func TestDeviceSignIn(t *testing.T) {
	s := &server{pending: 2}
	s.start(t)
	var out strings.Builder
	acc, err := SignIn(context.Background(), t.TempDir(), Login{Client: client, Device: true, Out: &out})
	if err != nil || acc != "ana@example.com" || !strings.Contains(out.String(), "ABCD") || s.pending != 0 {
		t.Fatal(acc, err, out.String())
	}
}

func TestSignInRefuses(t *testing.T) {
	for _, l := range []Login{{Client: "x"}, {Client: client, Tenant: "a/b"}, {}} {
		l.Out = io.Discard
		if l.Client == "" && DefaultClientID != "" {
			continue
		}
		if _, err := SignIn(context.Background(), t.TempDir(), l); err == nil {
			t.Errorf("%+v accepted", l)
		}
	}
	for _, a := range []string{"../x@y", "a/b@c", "nobody", "-a@b"} {
		if CheckAccount(a) == nil {
			t.Errorf("%q accepted", a)
		}
	}
}

func TestSeveralAccounts(t *testing.T) {
	dir := t.TempDir()
	for _, a := range []string{"a@example.com", "b@example.com"} {
		b, _ := json.Marshal(Credential{Account: a, Access: "x", Expires: time.Now().Add(time.Hour)})
		_ = os.WriteFile(file(dir, a), b, 0o600)
	}
	if _, err := Open(context.Background(), dir, ""); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("err = %v", err)
	}
	if s, err := Open(context.Background(), dir, "B@example.com"); err != nil || s.cred.Account != "b@example.com" {
		t.Fatal(err)
	}
}
