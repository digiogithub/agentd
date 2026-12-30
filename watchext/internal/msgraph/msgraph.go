// Package msgraph signs in to Microsoft accounts and reads Microsoft Graph.
//
// The sign-in (agentd-watch login microsoft) leaves one file per account in
// the credentials directory of the service; each look renews its tokens.
package msgraph

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/watchext"
	"github.com/digiogithub/agentd/watchext/internal/webapi"
)

// DefaultClientID is the app registration used when login gets no --client.
// Releases set it with -ldflags -X (docs/release.md). A public client has no
// secret: the id is not confidential.
var DefaultClientID = ""

// The servers; tests replace them.
var (
	Authority = "https://login.microsoftonline.com"
	Graph     = "https://graph.microsoft.com/v1.0"
)

const loginHint = "run: agentd-watch login microsoft"

// Credential is a signed-in account.
type Credential struct {
	Account string    `json:"account"` // address
	UserID  string    `json:"user_id"`
	Client  string    `json:"client"`
	Tenant  string    `json:"tenant"`
	Scopes  []string  `json:"scopes"`
	Refresh string    `json:"refresh_token"`
	Access  string    `json:"access_token"`
	Expires time.Time `json:"expires"`
}

// AccountOption is the option every Microsoft extension has.
func AccountOption() watchext.Option {
	return watchext.Option{Name: "account", Help: "Microsoft account to use (default: the only one signed in with agentd-watch login microsoft)"}
}

var accountRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._%+#'-]*@[A-Za-z0-9][A-Za-z0-9.-]*$`)

// CheckAccount validates the option account.
func CheckAccount(a string) error {
	if a != "" && (len(a) > 200 || !accountRe.MatchString(a)) {
		return errors.New("account must be an e-mail address")
	}
	return nil
}

// Who names the account for the approval text.
func Who(o map[string]string) string {
	if o["account"] == "" {
		return "la única cuenta de Microsoft con sesión iniciada"
	}
	return "la cuenta de Microsoft " + o["account"]
}

func file(dir, account string) string {
	return filepath.Join(dir, "microsoft-"+strings.ToLower(account)+".json")
}

// lock serializes changes of the credentials with other processes: a renewal
// must not overwrite a sign-in made meanwhile.
func lock(dir string) (unlock func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "microsoft.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func save(dir string, c Credential) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".microsoft-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), file(dir, c.Account))
}

// Accounts lists the signed-in accounts.
func Accounts(dir string) ([]string, error) {
	l, err := filepath.Glob(filepath.Join(dir, "microsoft-*.json"))
	if err != nil {
		return nil, err
	}
	for i, p := range l {
		l[i] = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "microsoft-"), ".json")
	}
	return l, nil
}

// Remove forgets an account.
func Remove(dir, account string) error {
	if err := CheckAccount(account); err != nil || account == "" {
		return errors.New("which account? give its e-mail address")
	}
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(file(dir, account)); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is not signed in", account)
	} else if err != nil {
		return err
	}
	return nil
}

func load(dir, account string) (Credential, error) {
	var c Credential
	if account == "" {
		l, err := Accounts(dir)
		if err != nil {
			return c, err
		}
		switch len(l) {
		case 0:
			return c, errors.New("no Microsoft account is signed in; " + loginHint)
		case 1:
			account = l[0]
		default:
			return c, errors.New("several Microsoft accounts are signed in: set the option account")
		}
	}
	b, err := os.ReadFile(file(dir, account))
	if errors.Is(err, os.ErrNotExist) {
		return c, fmt.Errorf("the Microsoft account %s is not signed in; %s", account, loginHint)
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, errors.New("the stored Microsoft sign-in cannot be read; " + loginHint)
	}
	return c, nil
}

// Session reads Graph as one account.
type Session struct {
	dir     string
	account string
	cred    Credential
}

// Open gives the session of an account ("" = the only one).
func Open(ctx context.Context, dir, account string) (*Session, error) {
	s := &Session{dir: dir, account: account}
	return s, s.renew(ctx, "")
}

// UserID is the id of the account in its directory.
func (s *Session) UserID() string { return s.cred.UserID }

// renew loads the credential and gets a new access token when the stored one
// ends soon or is the one that was refused.
func (s *Session) renew(ctx context.Context, refused string) error {
	unlock, err := lock(s.dir)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := load(s.dir, s.account)
	if err != nil {
		return err
	}
	if c.Access == "" || c.Access == refused || time.Until(c.Expires) < 2*time.Minute {
		t, err := token(ctx, c.Tenant, url.Values{"client_id": {c.Client}, "grant_type": {"refresh_token"},
			"refresh_token": {c.Refresh}, "scope": {strings.Join(c.Scopes, " ")}})
		if err != nil {
			var oe *oauthError
			if errors.As(err, &oe) && (oe.Code == "invalid_grant" || oe.Code == "interaction_required") {
				return fmt.Errorf("the Microsoft session of %s ended (%s); %s", c.Account, oe.Code, loginHint)
			}
			return err
		}
		t.into(&c)
		if err := save(s.dir, c); err != nil {
			return err
		}
	}
	s.cred = c
	return nil
}

// Get reads an address of Graph: a path, or a link Graph returned.
func (s *Session) Get(ctx context.Context, addr string, header map[string]string, v any) error {
	if strings.HasPrefix(addr, "/") {
		addr = Graph + addr
	}
	if !strings.HasPrefix(addr, Graph+"/") { // the token goes nowhere else
		return errors.New("microsoft graph: unexpected address")
	}
	h := map[string]string{"Accept": "application/json"}
	for k, x := range header {
		h[k] = x
	}
	for try := 0; ; try++ {
		h["Authorization"] = "Bearer " + s.cred.Access
		b, err := webapi.Do(ctx, http.MethodGet, addr, h, nil)
		if webapi.Status(err) == http.StatusUnauthorized && try == 0 {
			if err := s.renew(ctx, s.cred.Access); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return graphError(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			return errors.New("microsoft graph: unexpected answer")
		}
		return nil
	}
}

func graphError(err error) error {
	var e *webapi.Error
	if !errors.As(err, &e) {
		return fmt.Errorf("microsoft graph: %w", err)
	}
	var a struct {
		Error struct{ Code, Message string }
	}
	_ = json.Unmarshal(e.Body, &a)
	msg := strings.TrimSpace(a.Error.Code + " " + firstLine(a.Error.Message))
	if msg == "" {
		return fmt.Errorf("microsoft graph: %w", err)
	}
	return fmt.Errorf("microsoft graph: %w: %s", err, msg)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

type oauthError struct {
	Code string `json:"error"`
	Desc string `json:"error_description"`
}

func (e *oauthError) Error() string {
	return "microsoft sign-in: " + strings.TrimSpace(e.Code+": "+firstLine(e.Desc))
}

type tokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ID        string `json:"id_token"`
	ExpiresIn int    `json:"expires_in"`
}

func (t tokens) into(c *Credential) {
	c.Access, c.Expires = t.Access, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second).UTC()
	if t.Refresh != "" { // it changes at each use
		c.Refresh = t.Refresh
	}
}

// form posts to an OAuth endpoint of the tenant.
func form(ctx context.Context, tenant, endpoint string, q url.Values, v any) error {
	b, err := webapi.Do(ctx, http.MethodPost, Authority+"/"+url.PathEscape(tenant)+"/oauth2/v2.0/"+endpoint,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, strings.NewReader(q.Encode()))
	var e *webapi.Error
	if errors.As(err, &e) {
		var oe oauthError
		if json.Unmarshal(e.Body, &oe) == nil && oe.Code != "" {
			return &oe
		}
	}
	if err != nil {
		return fmt.Errorf("microsoft sign-in: %w", err)
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("microsoft sign-in: unexpected answer")
	}
	return nil
}

func token(ctx context.Context, tenant string, q url.Values) (tokens, error) {
	var t tokens
	if err := form(ctx, tenant, "token", q, &t); err != nil {
		return t, err
	}
	if t.Access == "" {
		return t, errors.New("microsoft sign-in: no token in the answer")
	}
	return t, nil
}

// identity reads who signed in. The id token comes straight from the token
// endpoint over TLS, so its signature adds nothing.
func identity(idToken string) (account, userID string, err error) {
	p := strings.Split(idToken, ".")
	if len(p) != 3 {
		return "", "", errors.New("microsoft sign-in: no identity in the answer")
	}
	b, err := base64.RawURLEncoding.DecodeString(p[1])
	if err != nil {
		return "", "", errors.New("microsoft sign-in: bad identity in the answer")
	}
	var c struct {
		Name  string `json:"preferred_username"`
		Email string
		OID   string
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return "", "", errors.New("microsoft sign-in: bad identity in the answer")
	}
	for _, a := range []string{c.Name, c.Email} {
		if a != "" && CheckAccount(a) == nil {
			return strings.ToLower(a), c.OID, nil
		}
	}
	return "", "", errors.New("microsoft sign-in: the account has no address")
}
