package team

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// StatementPrefix starts the first line of every statement, followed by the type.
const StatementPrefix = "agentd-team/1 "

// Statement types.
const (
	TypeRoster       = "roster"
	TypeReview       = "review"
	TypeConfirm      = "confirm"
	TypeForceRelease = "force_release"
	TypeAsk          = "ask" // the qhash input; never signed
)

// Review decisions.
const (
	DecisionApprove = "approve"
	DecisionReject  = "reject"
	DecisionChanges = "changes"
)

// Confirm decisions (DecisionReject is shared).
const DecisionConfirm = "confirm"

// GenesisPrev is the prev field of the genesis roster.
const GenesisPrev = "-"

// ErrBadStatement wraps every statement validation error.
var ErrBadStatement = errors.New("team: bad statement")

var (
	userRE = regexp.MustCompile(`^[a-z0-9._-]{1,32}$`)
	nameRE = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
)

// ValidUser reports whether s is a valid team user name.
func ValidUser(s string) bool { return userRE.MatchString(s) }

// ValidName reports whether s is a valid team, channel or resource name.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// FormatTime formats t as a statement time (TimeLayout).
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// TimeLayout is the only accepted statement time form: RFC 3339, UTC, whole
// seconds, "Z" suffix.
const TimeLayout = "2006-01-02T15:04:05Z"

// ParseTime parses a statement time; anything but TimeLayout (offsets,
// fractional seconds, lowercase letters) is refused.
func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(TimeLayout, s)
	if err != nil || t.Format(TimeLayout) != s {
		return time.Time{}, fmt.Errorf("%w: time %q is not %s", ErrBadStatement, s, TimeLayout)
	}
	return t, nil
}

// Statement is a canonical, signable byte string built from fixed lines.
type Statement interface {
	// Type is the statement type (first line).
	Type() string
	// Bytes validates the fields and returns the canonical bytes.
	Bytes() ([]byte, error)
}

// StatementHash is the hex SHA-256 of a statement's bytes (roster prev,
// genesis hash, confirm.review, qhash).
func StatementHash(st Statement) (string, error) {
	b, err := st.Bytes()
	if err != nil {
		return "", err
	}
	return HashHex(b), nil
}

// builder writes "key=value\n" lines and records the first bad value.
type builder struct {
	b   strings.Builder
	err error
}

func newBuilder(typ string) *builder {
	w := &builder{}
	w.b.WriteString(StatementPrefix)
	w.b.WriteString(typ)
	w.b.WriteByte('\n')
	return w
}

func (w *builder) field(key, value string) {
	if w.err == nil && strings.ContainsAny(value, "\n\r\x00") {
		w.err = fmt.Errorf("%w: %s contains a newline or NUL", ErrBadStatement, key)
	}
	w.b.WriteString(key)
	w.b.WriteByte('=')
	w.b.WriteString(value)
	w.b.WriteByte('\n')
}

func (w *builder) check(ok bool, format string, args ...any) {
	if w.err == nil && !ok {
		w.err = fmt.Errorf("%w: "+format, append([]any{ErrBadStatement}, args...)...)
	}
}

func (w *builder) time(key, value string) time.Time {
	t, err := ParseTime(value)
	if w.err == nil && err != nil {
		w.err = fmt.Errorf("%s: %w", key, err)
	}
	w.field(key, value)
	return t
}

func (w *builder) done() ([]byte, error) {
	if w.err != nil {
		return nil, w.err
	}
	return []byte(w.b.String()), nil
}

// RosterStatement is the signed head of one roster version.
type RosterStatement struct {
	Team     string `json:"team"`
	Version  uint64 `json:"version"`
	Prev     string `json:"prev"`      // hex SHA-256 of the previous roster statement, "-" for genesis
	Body     string `json:"body"`      // hex SHA-256 of the roster body as stored
	IssuedAt string `json:"issued_at"` // RFC 3339 UTC
}

// Type implements Statement.
func (RosterStatement) Type() string { return TypeRoster }

// Bytes implements Statement.
func (s RosterStatement) Bytes() ([]byte, error) {
	w := newBuilder(TypeRoster)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(s.Version >= 1, "version must be >= 1")
	w.check(s.Version == 1 && s.Prev == GenesisPrev || s.Version > 1 && validHash(s.Prev),
		"prev %q does not fit version %d", s.Prev, s.Version)
	w.check(validHash(s.Body), "body hash %q", s.Body)
	w.field("team", s.Team)
	w.field("version", strconv.FormatUint(s.Version, 10))
	w.field("prev", s.Prev)
	w.field("body", s.Body)
	w.time("issued_at", s.IssuedAt)
	return w.done()
}

// ReviewStatement is a reviewer's answer to a cross ask.
type ReviewStatement struct {
	Team     string `json:"team"`
	Ask      string `json:"ask"`
	QHash    string `json:"qhash"`
	Reviewer string `json:"reviewer"`
	Decision string `json:"decision"` // approve | reject | changes
	Text     string `json:"text"`     // TextHash of the reviewer text
	At       string `json:"at"`
	Expires  string `json:"expires"`
}

// Type implements Statement.
func (ReviewStatement) Type() string { return TypeReview }

// Bytes implements Statement.
func (s ReviewStatement) Bytes() ([]byte, error) {
	w := newBuilder(TypeReview)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(s.Ask != "", "ask id is empty")
	w.check(validHash(s.QHash), "qhash %q", s.QHash)
	w.check(ValidUser(s.Reviewer), "reviewer %q", s.Reviewer)
	w.check(s.Decision == DecisionApprove || s.Decision == DecisionReject || s.Decision == DecisionChanges,
		"review decision %q", s.Decision)
	w.check(validHash(s.Text), "text hash %q", s.Text)
	w.field("team", s.Team)
	w.field("ask", s.Ask)
	w.field("qhash", s.QHash)
	w.field("reviewer", s.Reviewer)
	w.field("decision", s.Decision)
	w.field("text", s.Text)
	at := w.time("at", s.At)
	exp := w.time("expires", s.Expires)
	w.check(exp.After(at), "expires is not after at")
	return w.done()
}

// ConfirmStatement is the owner's decision over a review (or, with
// ask_outbound = owner_first, over the bare question).
type ConfirmStatement struct {
	Team     string `json:"team"`
	Ask      string `json:"ask"`
	QHash    string `json:"qhash"`
	Owner    string `json:"owner"`
	Review   string `json:"review"`   // hex SHA-256 of the review statement, or PreReview
	Decision string `json:"decision"` // confirm | reject
	Text     string `json:"text"`     // TextHash of the owner's instruction ("" hashed when none)
	At       string `json:"at"`
}

// PreReview is the review field of an owner_first pre-approval: the owner
// confirms the bare question before any reviewer has answered.
const PreReview = "-"

// IsPre reports whether the confirm statement is an owner_first pre-approval.
func (s ConfirmStatement) IsPre() bool { return s.Review == PreReview }

// Type implements Statement.
func (ConfirmStatement) Type() string { return TypeConfirm }

// Bytes implements Statement.
func (s ConfirmStatement) Bytes() ([]byte, error) {
	w := newBuilder(TypeConfirm)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(s.Ask != "", "ask id is empty")
	w.check(validHash(s.QHash), "qhash %q", s.QHash)
	w.check(ValidUser(s.Owner), "owner %q", s.Owner)
	w.check(validHash(s.Review) || s.Review == PreReview, "review hash %q", s.Review)
	w.check(s.Decision == DecisionConfirm || s.Decision == DecisionReject, "confirm decision %q", s.Decision)
	w.check(validHash(s.Text), "text hash %q", s.Text)
	w.field("team", s.Team)
	w.field("ask", s.Ask)
	w.field("qhash", s.QHash)
	w.field("owner", s.Owner)
	w.field("review", s.Review)
	w.field("decision", s.Decision)
	w.field("text", s.Text)
	w.time("at", s.At)
	return w.done()
}

// ForceReleaseStatement is a steward's or admin's forced release of a lease.
type ForceReleaseStatement struct {
	Team     string `json:"team"`
	Resource string `json:"resource"`
	Lease    string `json:"lease"`
	By       string `json:"by"`
	At       string `json:"at"`
}

// Type implements Statement.
func (ForceReleaseStatement) Type() string { return TypeForceRelease }

// Bytes implements Statement.
func (s ForceReleaseStatement) Bytes() ([]byte, error) {
	w := newBuilder(TypeForceRelease)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(ValidName(s.Resource), "resource %q", s.Resource)
	w.check(s.Lease != "", "lease id is empty")
	w.check(ValidUser(s.By), "by %q", s.By)
	w.field("team", s.Team)
	w.field("resource", s.Resource)
	w.field("lease", s.Lease)
	w.field("by", s.By)
	w.time("at", s.At)
	return w.done()
}

// AskStatement holds the fields an ask's qhash is computed from. Question and
// Options are the raw texts: the statement carries their hashes. It is never
// signed; QHash binds reviews and confirmations to the exact question.
type AskStatement struct {
	Team     string   `json:"team"`
	Ask      string   `json:"ask"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Task     string   `json:"task,omitempty"`
	Created  string   `json:"created"`
}

// Type implements Statement.
func (AskStatement) Type() string { return TypeAsk }

// OptionsHash is the hex SHA-256 of options joined by "\n" (no options =
// SHA-256 of "").
func OptionsHash(options []string) string { return TextHash(strings.Join(options, "\n")) }

// Bytes implements Statement. An option may not contain a newline (the join
// would be ambiguous); the question text may.
func (s AskStatement) Bytes() ([]byte, error) {
	w := newBuilder(TypeAsk)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(s.Ask != "", "ask id is empty")
	w.check(s.From != "", "from is empty")
	w.check(s.To != "", "to is empty")
	w.check(s.Question != "", "question is empty")
	for _, o := range s.Options {
		w.check(o != "" && !strings.ContainsAny(o, "\n\r\x00"), "option %q", o)
	}
	w.field("team", s.Team)
	w.field("ask", s.Ask)
	w.field("from", s.From)
	w.field("to", s.To)
	w.field("question", TextHash(s.Question))
	w.field("options", OptionsHash(s.Options))
	w.field("task", s.Task)
	w.time("created", s.Created)
	return w.done()
}

// QHash is the hex SHA-256 of the ask statement bytes.
func (s AskStatement) QHash() (string, error) { return StatementHash(s) }

// Signature is the {kid, sig} pair carried next to a statement's fields.
type Signature struct {
	KID string `json:"kid"`
	Sig string `json:"sig"` // B64 of the ES256 DER signature
}

// PubResolver returns the SPKI DER public key of a key id (ErrUnknownKID when
// the id is not known).
type PubResolver func(kid string) ([]byte, error)

// SignStatement signs st with priv; the key id is derived from priv's public key.
func SignStatement(priv *ecdsa.PrivateKey, st Statement) (Signature, error) {
	b, err := st.Bytes()
	if err != nil {
		return Signature{}, err
	}
	spki, err := MarshalPublicKey(&priv.PublicKey)
	if err != nil {
		return Signature{}, err
	}
	sig, err := Sign(priv, b)
	if err != nil {
		return Signature{}, err
	}
	return Signature{KID: KeyID(spki), Sig: EncodeB64(sig)}, nil
}

// VerifyStatement rebuilds st's bytes and checks sig with the key resolve
// returns for sig.KID. The resolved key's id must equal the kid.
func VerifyStatement(st Statement, sig Signature, resolve PubResolver) error {
	b, err := st.Bytes()
	if err != nil {
		return err
	}
	if !ValidKID(sig.KID) {
		return fmt.Errorf("%w %q", ErrUnknownKID, sig.KID)
	}
	if resolve == nil {
		return ErrUnknownKID
	}
	pub, err := resolve(sig.KID)
	if err != nil {
		return err
	}
	if KeyID(pub) != sig.KID {
		return fmt.Errorf("%w: key does not match kid %s", ErrBadKey, sig.KID)
	}
	der, err := DecodeB64(sig.Sig)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	return Verify(pub, b, der)
}

// SignedRoster is a roster statement with its signature, as on the wire.
type SignedRoster struct {
	RosterStatement
	Signature
}

// Verify checks the signature with resolve.
func (s SignedRoster) Verify(resolve PubResolver) error {
	return VerifyStatement(s.RosterStatement, s.Signature, resolve)
}

// SignedReview is a review statement with its signature, as on the wire.
type SignedReview struct {
	ReviewStatement
	Signature
}

// Verify checks the signature with resolve.
func (s SignedReview) Verify(resolve PubResolver) error {
	return VerifyStatement(s.ReviewStatement, s.Signature, resolve)
}

// SignedConfirm is a confirm statement with its signature, as on the wire.
type SignedConfirm struct {
	ConfirmStatement
	Signature
}

// Verify checks the signature with resolve.
func (s SignedConfirm) Verify(resolve PubResolver) error {
	return VerifyStatement(s.ConfirmStatement, s.Signature, resolve)
}

// SignedForceRelease is a force_release statement with its signature.
type SignedForceRelease struct {
	ForceReleaseStatement
	Signature
}

// Verify checks the signature with resolve.
func (s SignedForceRelease) Verify(resolve PubResolver) error {
	return VerifyStatement(s.ForceReleaseStatement, s.Signature, resolve)
}
