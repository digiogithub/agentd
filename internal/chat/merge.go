package chat

import (
	"strings"
	"unicode"
)

// PromptKey normalises a user prompt for matching between sources: spaces
// collapsed, lower case, the first 60 runes.
func PromptKey(s string) string {
	var b strings.Builder
	n, space := 0, false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
			n++
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
		n++
		if n >= 60 {
			break
		}
	}
	return b.String()
}

// UserKeys lists the PromptKey of every user item, oldest first.
func UserKeys(items []Item) []string {
	var out []string
	for _, it := range items {
		if it.Kind == KindUser {
			if k := PromptKey(it.Text); k != "" {
				out = append(out, k)
			}
		}
	}
	return out
}

// Merge appends to the transcript items what the screen shows beyond them:
// the screen items after the screen's copy of the transcript's last user
// prompt, minus the ones the transcript already has (same kinds in order).
// Those are marked Live. A transcript tool call still running takes the
// output the screen shows for it. With no matching prompt on the screen
// nothing is added: the transcript stands alone.
func Merge(tr, scr []Item) []Item {
	out := append([]Item(nil), tr...)
	lastUser := -1
	for i := len(tr) - 1; i >= 0; i-- {
		if tr[i].Kind == KindUser {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return out
	}
	key := PromptKey(tr[lastUser].Text)
	start := -1
	for i := len(scr) - 1; i >= 0; i-- {
		if scr[i].Kind == KindUser && SamePrompt(PromptKey(scr[i].Text), key) {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return out
	}
	tail := content(scr[start:])
	j := 0
	for i := lastUser + 1; i < len(out) && j < len(tail); i++ {
		k := out[i].Kind
		if k != KindAgent && k != KindTool {
			continue
		}
		if tail[j].Kind != k {
			break
		}
		if k == KindTool && out[i].Running && tail[j].Text != "" {
			out[i].Text = tail[j].Text
			out[i].Live = true
		}
		j++
	}
	for _, it := range tail[j:] {
		it.Live = true
		out = append(out, it)
	}
	return out
}

// content keeps the agent and tool items (status notes and gaps are screen
// chrome the transcript does not need).
func content(items []Item) []Item {
	var out []Item
	for _, it := range items {
		if it.Kind == KindAgent || it.Kind == KindTool {
			out = append(out, it)
		}
	}
	return out
}

// SamePrompt compares two PromptKeys: the screen may show a prompt cut or wrapped differently, so
// one key being a prefix of the other (at least 8 runes) is enough.
func SamePrompt(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	return len([]rune(short)) >= 8 && strings.HasPrefix(long, short)
}
