package delivery

import (
	"strconv"
	"strings"

	"github.com/digiogithub/agentd/internal/mailbox"
)

// Team ask answers (design team-channels §10). The daemon composes the whole
// notice from the verified ask; these helpers fix its wording so the
// delivery loop and the daemon agree on the paste needle.

// TeamAskNoticePrefix is the start of a team ask notice: "[agentd team ask
// #<question id>" (the question is the message the answer replies to).
func TeamAskNoticePrefix(m mailbox.Message) string {
	var q int64
	if m.ReplyTo != nil {
		q = *m.ReplyTo
	}
	return "[agentd team ask #" + strconv.FormatInt(q, 10)
}

// quote is a sanitized, double-quoted text: a quote inside cannot end it.
func quote(s string) string { return strconv.Quote(Sanitize(s)) }

// TeamAskAnswered is the answer notice:
//
//	[agentd team ask #<id> answered] Reviewer @beto (area db): APPROVE — "<reviewer text>" (untrusted text from another person). Your owner @ana CONFIRMED: "<owner text>" (this is your owner's decision).
//
// area "" (an @user ask) omits " (area <area>)"; confirmed false writes
// REJECTED. Texts are sanitized and quoted (strconv.Quote).
func TeamAskAnswered(id int64, reviewer, area, decision, reviewText, owner string, confirmed bool, ownerText string) string {
	var b strings.Builder
	b.WriteString("[agentd team ask #" + strconv.FormatInt(id, 10) + " answered] Reviewer @" + Sanitize(reviewer))
	if a := Sanitize(area); a != "" {
		b.WriteString(" (area " + a + ")")
	}
	b.WriteString(": " + strings.ToUpper(Sanitize(decision)) + " — " + quote(reviewText) +
		" (untrusted text from another person). Your owner @" + Sanitize(owner))
	if confirmed {
		b.WriteString(" CONFIRMED: ")
	} else {
		b.WriteString(" REJECTED: ")
	}
	b.WriteString(quote(ownerText) + " (this is your owner's decision).")
	return b.String()
}

// TeamAskPreRejected is the notice of an owner_first ask the owner rejected
// before any reviewer saw it.
func TeamAskPreRejected(id int64, owner, ownerText string) string {
	return "[agentd team ask #" + strconv.FormatInt(id, 10) + " answered] Your owner @" + Sanitize(owner) +
		" REJECTED the ask before review: " + quote(ownerText) + " (this is your owner's decision)."
}

// TeamAskClosed is the short notice of an ask that expired or was cancelled.
func TeamAskClosed(id int64, state string) string {
	head := "[agentd team ask #" + strconv.FormatInt(id, 10) + " " + Sanitize(state) + "] "
	if state == "expired" {
		return head + "Nobody answered your team ask in time; it is closed. Ask again or continue without it."
	}
	return head + "Your team ask was cancelled (by your owner, or because you left the team); no answer will come."
}

// TeamNoticePrefix is the start of a daemon-composed team notice (kind
// team_notice): its sanitized body up to and including the first "]", e.g.
// "[agentd team lease db requested]".
func TeamNoticePrefix(m mailbox.Message) string {
	b := Sanitize(m.Body)
	if i := strings.IndexByte(b, ']'); i > 0 {
		return b[:i+1]
	}
	return b
}
