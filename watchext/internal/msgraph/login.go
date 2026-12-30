package msgraph

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Login are the settings of a sign-in.
type Login struct {
	Client string // app registration ("" = DefaultClientID)
	Tenant string // "" = common: any organization, and personal accounts
	Teams  bool   // also read Teams chats
	Device bool   // sign in with a code on another device
	Port   int    // local port of the browser sign-in (0 = any)
	// Open shows an address in the user's browser (nil = only print it).
	Open func(addr string) error
	Out  io.Writer
}

var (
	clientRe = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
	tenantRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,200}$`)
)

// SignIn asks the user to sign in and stores the account in dir.
func SignIn(ctx context.Context, dir string, l Login) (account string, err error) {
	if l.Client == "" {
		l.Client = DefaultClientID
	}
	if l.Client == "" {
		return "", errors.New("this build has no Microsoft app registration: give yours with --client (README, \"Microsoft accounts\")")
	}
	if !clientRe.MatchString(l.Client) {
		return "", errors.New("--client must be the application (client) id")
	}
	if l.Tenant == "" {
		l.Tenant = "common"
	}
	if !tenantRe.MatchString(l.Tenant) {
		return "", errors.New("bad --tenant")
	}
	c := Credential{Client: l.Client, Tenant: l.Tenant, Scopes: []string{"openid", "profile", "offline_access", "Mail.Read"}}
	if l.Teams {
		c.Scopes = append(c.Scopes, "Chat.Read")
	}
	var t tokens
	if l.Device {
		t, err = device(ctx, l, c)
	} else {
		t, err = browser(ctx, l, c)
	}
	if err != nil {
		return "", err
	}
	if t.Refresh == "" {
		return "", errors.New("microsoft sign-in: no lasting session was granted")
	}
	if c.Account, c.UserID, err = identity(t.ID); err != nil {
		return "", err
	}
	t.into(&c)
	unlock, err := lock(dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	return c.Account, save(dir, c)
}

func random() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// browser is the authorization code flow with PKCE and a loopback redirect.
func browser(ctx context.Context, l Login, c Credential) (tokens, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", l.Port))
	if err != nil {
		return tokens{}, err
	}
	state, verifier := random(), random()
	sum := sha256.Sum256([]byte(verifier))
	redirect := fmt.Sprintf("http://localhost:%d", ln.Addr().(*net.TCPAddr).Port)
	type answer struct {
		code string
		err  error
	}
	got := make(chan answer, 1)
	s := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/" || q.Get("state") != state { // not the answer to this sign-in
			http.NotFound(w, r)
			return
		}
		a := answer{code: q.Get("code")}
		if a.code == "" {
			a.err = &oauthError{Code: q.Get("error"), Desc: q.Get("error_description")}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if a.err != nil {
			fmt.Fprintln(w, "The sign-in failed. See the terminal.")
		} else {
			fmt.Fprintln(w, "Done. You can close this page and go back to the terminal.")
		}
		select {
		case got <- a:
		default:
		}
	})}
	go func() { _ = s.Serve(ln) }()
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.Shutdown(sctx) // the page is sent first
	}()
	addr := Authority + "/" + url.PathEscape(l.Tenant) + "/oauth2/v2.0/authorize?" + url.Values{
		"client_id": {c.Client}, "response_type": {"code"}, "response_mode": {"query"}, "redirect_uri": {redirect},
		"scope": {strings.Join(c.Scopes, " ")}, "state": {state}, "prompt": {"select_account"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}.Encode()
	fmt.Fprintf(l.Out, "Sign in to Microsoft in your browser:\n\n%s\n\n", addr)
	if l.Open != nil {
		if err := l.Open(addr); err != nil {
			fmt.Fprintln(l.Out, "(the browser did not open: copy the address)")
		}
	}
	var a answer
	select {
	case a = <-got:
	case <-ctx.Done():
		return tokens{}, errors.New("nobody signed in")
	}
	if a.err != nil {
		return tokens{}, a.err
	}
	return token(ctx, l.Tenant, url.Values{"client_id": {c.Client}, "grant_type": {"authorization_code"}, "code": {a.code},
		"redirect_uri": {redirect}, "code_verifier": {verifier}, "scope": {strings.Join(c.Scopes, " ")}})
}

// device is the device code flow. Many organizations block it.
func device(ctx context.Context, l Login, c Credential) (tokens, error) {
	var d struct {
		Code     string `json:"device_code"`
		UserCode string `json:"user_code"`
		URI      string `json:"verification_uri"`
		Expires  int    `json:"expires_in"`
		Interval int    `json:"interval"`
	}
	if err := form(ctx, l.Tenant, "devicecode", url.Values{"client_id": {c.Client}, "scope": {strings.Join(c.Scopes, " ")}}, &d); err != nil {
		return tokens{}, err
	}
	fmt.Fprintf(l.Out, "Open %s on any device and type the code: %s\n", d.URI, d.UserCode)
	wait := time.Duration(d.Interval) * time.Second
	ctx, cancel := context.WithTimeout(ctx, time.Duration(d.Expires)*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return tokens{}, errors.New("nobody signed in")
		case <-time.After(wait):
		}
		t, err := token(ctx, l.Tenant, url.Values{"client_id": {c.Client}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {d.Code}})
		var oe *oauthError
		switch {
		case errors.As(err, &oe) && oe.Code == "authorization_pending":
		case errors.As(err, &oe) && oe.Code == "slow_down":
			wait += 5 * time.Second
		default:
			return t, err
		}
	}
}
