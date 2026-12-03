package team

// Cross ask helpers (design §5, §10), story AGED-US-0058: argument checks
// shared by the hub and the daemons, and the checks of signed reviews and
// confirmations against a stored ask. The hub runs CheckReview/CheckConfirm
// before it stores a statement; the asking agent's owner daemon runs VerifyAsk
// over the whole ask before it delivers anything to the agent.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// EventAskRejected is the hub event of an ask the owner rejected (pinned by
// implementation: §8.1 lists no kind for it).
const EventAskRejected = "ask.rejected"

// ErrAskVerify wraps every failed ask check.
var ErrAskVerify = errors.New("team: ask verification failed")

// AskClockSkew is how far in the future a statement's at may be.
const AskClockSkew = 5 * time.Minute

var askTaskRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidAskTask reports whether s is a valid task id ("" = none).
func ValidAskTask(s string) bool { return s == "" || askTaskRE.MatchString(s) }

// AskStateResult answers ask_answer, ask_confirm and ask_cancel (pinned by
// implementation).
type AskStateResult struct {
	Ask   string `json:"ask"`
	State string `json:"state"`
}

// CheckAskArgs validates the question, options and task of an ask (maxBytes
// = the policy's max_msg_bytes for the question).
func CheckAskArgs(question string, options []string, task string, maxBytes int) error {
	if strings.TrimSpace(question) == "" {
		return fmt.Errorf("empty question")
	}
	if strings.ContainsRune(question, 0) {
		return fmt.Errorf("the question contains a NUL byte")
	}
	if maxBytes > 0 && len(question) > maxBytes {
		return fmt.Errorf("question longer than %d bytes (policy max_msg_bytes)", maxBytes)
	}
	if len(options) > MaxAskOptions {
		return fmt.Errorf("at most %d options", MaxAskOptions)
	}
	for _, o := range options {
		if strings.TrimSpace(o) == "" || strings.ContainsAny(o, "\n\r\x00") || utf8.RuneCountInString(o) > MaxAskOptionRunes {
			return fmt.Errorf("options: one line of 1..%d characters each", MaxAskOptionRunes)
		}
	}
	if !ValidAskTask(task) {
		return fmt.Errorf("task id %q ([A-Za-z0-9._-]{1,64})", task)
	}
	return nil
}

// ApproverResolver resolves only the devices of user in b; with policy
// approvals_require_hw only hardware-backed ones.
func ApproverResolver(b *RosterBody, user string) PubResolver {
	return func(kid string) ([]byte, error) {
		m, d, ok := b.DeviceByKID(kid)
		switch {
		case !ok:
			return nil, fmt.Errorf("%w %q", ErrUnknownKID, kid)
		case m.User != user:
			return nil, fmt.Errorf("%w: key %s is not a device of %s", ErrAskVerify, kid, user)
		case m.Expired(time.Now()):
			return nil, fmt.Errorf("%w: member %s has expired", ErrAskVerify, user)
		case b.Policy.ApprovalsRequireHW && !d.HW:
			return nil, fmt.Errorf("%w: key %s is not hardware-backed (policy approvals_require_hw)", ErrAskVerify, kid)
		}
		return DecodeB64(d.Pub)
	}
}

func askErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrAskVerify}, args...)...)
}

// checkAt refuses a statement time after now + AskClockSkew or after the ask's
// expiry (now zero = no clock check).
func checkAt(what, at, expires string, now time.Time) error {
	t, err := ParseTime(at)
	if err != nil {
		return askErr("%s at: %v", what, err)
	}
	exp, err := ParseTime(expires)
	if err != nil {
		return askErr("ask expires: %v", err)
	}
	if t.After(exp) {
		return askErr("%s was signed after the ask expired", what)
	}
	if !now.IsZero() && t.After(now.Add(AskClockSkew)) {
		return askErr("%s at is in the future", what)
	}
	return nil
}

// CheckReview checks a signed review and its text against ask a: team, ask
// id, qhash, a reviewer of the ask, the text hash, expires equal to the ask's
// and a signature by a device of the reviewer in b. now zero skips the clock
// check (verifiers of old asks).
func CheckReview(a *AskInfo, r SignedReview, text string, b *RosterBody, now time.Time) error {
	switch {
	case r.Team != a.Team:
		return askErr("review team %q", r.Team)
	case r.Ask != a.Ask:
		return askErr("review of another ask (%q)", r.Ask)
	case r.QHash != a.QHash:
		return askErr("review qhash differs from the ask")
	case !slices.Contains(a.Reviewers, r.Reviewer):
		return askErr("%s is not a reviewer of the ask", r.Reviewer)
	case r.Text != TextHash(text):
		return askErr("review text does not match its hash")
	case r.Expires != a.Expires:
		return askErr("review expires %q is not the ask's %q", r.Expires, a.Expires)
	}
	if err := checkAt("review", r.At, a.Expires, now); err != nil {
		return err
	}
	if err := r.Verify(ApproverResolver(b, r.Reviewer)); err != nil {
		return fmt.Errorf("%w: review signature: %w", ErrAskVerify, err)
	}
	return nil
}

// CheckConfirm checks a signed confirmation and its text against ask a: a
// pre-approval (review "-") when review is nil, else a confirmation whose
// review field is the hash of that review statement; signed by a device of
// the ask's owner in b.
func CheckConfirm(a *AskInfo, c SignedConfirm, text string, review *SignedReview, b *RosterBody, now time.Time) error {
	switch {
	case c.Team != a.Team:
		return askErr("confirm team %q", c.Team)
	case c.Ask != a.Ask:
		return askErr("confirmation of another ask (%q)", c.Ask)
	case c.QHash != a.QHash:
		return askErr("confirm qhash differs from the ask")
	case c.Owner != a.Owner:
		return askErr("confirm owner %q is not the ask's owner", c.Owner)
	case c.Text != TextHash(text):
		return askErr("confirm text does not match its hash")
	}
	if review == nil {
		if !c.IsPre() {
			return askErr("expected a pre-approval (review %q)", PreReview)
		}
	} else {
		if c.IsPre() {
			return askErr("a pre-approval cannot confirm a review")
		}
		h, err := StatementHash(review.ReviewStatement)
		if err != nil {
			return askErr("review: %v", err)
		}
		if c.Review != h {
			return askErr("the confirmation is over another review")
		}
	}
	if err := checkAt("confirm", c.At, a.Expires, now); err != nil {
		return err
	}
	if err := c.Verify(ApproverResolver(b, a.Owner)); err != nil {
		return fmt.Errorf("%w: confirm signature: %w", ErrAskVerify, err)
	}
	return nil
}

// AskReviewArea returns the area of an "area:x" target ("" for "@user").
func AskReviewArea(to string) string {
	area, _ := strings.CutPrefix(to, "area:")
	if area == to {
		return ""
	}
	return area
}

// VerifyAsk is the owner daemon's check of a closed ask before anything
// reaches the agent (design §10 step 4): the qhash recomputed from the stored
// question, options and task; the owner a member and the asking user; for
// confirmed and rejected asks the signatures of the pre-approval (if any), the
// review and the confirmation against roster b, the review hash inside the
// confirmation, the text hashes, expiry and the hw policy; decisions agree
// with the state. Expired and cancelled asks only need the qhash.
func VerifyAsk(a *AskInfo, teamName string, b *RosterBody) error {
	if a.Team != teamName {
		return askErr("ask of team %q", a.Team)
	}
	q, err := a.AskStatement.QHash()
	if err != nil {
		return askErr("ask: %v", err)
	}
	if q != a.QHash {
		return askErr("qhash does not match the stored question")
	}
	user, _, ok := strings.Cut(a.From, "/")
	if !ok || user != a.Owner {
		return askErr("from %q is not an agent of the owner %q", a.From, a.Owner)
	}
	if _, ok := b.MemberByUser(a.Owner); !ok {
		return askErr("owner %s is not in the roster", a.Owner)
	}
	created, err := ParseTime(a.Created)
	if err != nil {
		return askErr("created: %v", err)
	}
	if exp, err := ParseTime(a.Expires); err != nil || !exp.After(created) {
		return askErr("expires %q", a.Expires)
	}
	if a.State == AskExpired || a.State == AskCancelled {
		return nil
	}
	if a.State != AskConfirmed && a.State != AskRejected {
		return askErr("state %q is not final", a.State)
	}
	if a.Pre != nil {
		if err := CheckConfirm(a, *a.Pre, a.PreText, nil, b, time.Time{}); err != nil {
			return err
		}
		if a.Pre.Decision == DecisionReject {
			if a.State != AskRejected || a.Review != nil || a.Confirm != nil {
				return askErr("a rejected pre-approval cannot carry a review")
			}
			return nil
		}
	}
	if a.Review == nil || a.Confirm == nil {
		return askErr("a %s ask needs a review and a confirmation", a.State)
	}
	if err := CheckReview(a, *a.Review, a.ReviewText, b, time.Time{}); err != nil {
		return err
	}
	if err := CheckConfirm(a, *a.Confirm, a.ConfirmText, a.Review, b, time.Time{}); err != nil {
		return err
	}
	want := AskConfirmed
	if a.Confirm.Decision == DecisionReject {
		want = AskRejected
	}
	if a.State != want {
		return askErr("state %q does not match the confirmation %q", a.State, a.Confirm.Decision)
	}
	return nil
}
