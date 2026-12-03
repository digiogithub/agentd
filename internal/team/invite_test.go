package team

import (
	"bytes"
	"strings"
	"testing"
)

func TestInviteRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	code := bytes.Repeat([]byte{9}, 32)
	for _, g := range []string{"", strings.Repeat("ab", 32)} {
		inv := Invite{RelayURL: "https://relay.example", Route: strings.Repeat("a", 26), HubKey: key,
			ID: "0123456789abcdef", Code: code, Team: "acme", Genesis: g}
		got, err := ParseInvite(inv.String())
		if err != nil {
			t.Fatalf("parse %q: %v", inv.String(), err)
		}
		if got.Team != "acme" || got.Genesis != g || !bytes.Equal(got.HubKey, key) || !bytes.Equal(got.Code, code) || got.Bootstrap() != (g == "") {
			t.Fatalf("round trip mismatch: %+v", got)
		}
	}
}

func TestInviteRejects(t *testing.T) {
	good := Invite{RelayURL: "https://relay.example", Route: strings.Repeat("a", 26), HubKey: bytes.Repeat([]byte{1}, 32),
		ID: "0123456789abcdef", Code: bytes.Repeat([]byte{2}, 32), Team: "acme"}.String()
	for _, s := range []string{
		strings.Replace(good, "agentd://team", "agentd://relay", 1),
		strings.Replace(good, "v=1", "v=2", 1),
		strings.Replace(good, "https%3A%2F%2Frelay.example", "http%3A%2F%2Frelay.example", 1),
		strings.Replace(good, "t=acme", "t=ACME", 1),
		good + "&g=xyz",
	} {
		if _, err := ParseInvite(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
