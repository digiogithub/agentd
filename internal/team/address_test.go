package team

import (
	"errors"
	"testing"
)

func TestParseAddress(t *testing.T) {
	ok := map[string]Address{
		"team:acme/#backend":          {Kind: AddrChannel, Team: "acme", Channel: "backend"},
		"team:acme/@beto":             {Kind: AddrUser, Team: "acme", User: "beto"},
		"team:acme/beto/claude@api":   {Kind: AddrSession, Team: "acme", User: "beto", Session: "claude@api"},
		"team:acme/beto/Codex_2.x-y":  {Kind: AddrSession, Team: "acme", User: "beto", Session: "Codex_2.x-y"},
		"team:acme/area:db":           {Kind: AddrArea, Team: "acme", Area: "db"},
		"team:a.b-c_1/area:infra/k8s": {Kind: AddrArea, Team: "a.b-c_1", Area: "infra/k8s"},
	}
	for s, want := range ok {
		got, err := ParseAddress(s)
		if err != nil || got != want {
			t.Errorf("%s: %+v %v", s, got, err)
			continue
		}
		if got.String() != s {
			t.Errorf("round trip %s -> %s", s, got.String())
		}
		back, err := ParseTarget(got.Team, got.Target())
		if err != nil || back != got {
			t.Errorf("target %s: %v", got.Target(), err)
		}
	}
	for _, s := range []string{"", "acme/#x", "team:", "team:acme", "team:acme/", "team:Acme/#x",
		"team:acme/#", "team:acme/#Back", "team:acme/@", "team:acme/@Beto", "team:acme/beto",
		"team:acme/beto/", "team:acme/beto/a b", "team:acme/beto/x/y", "team:acme/area:",
		"team:acme/area:db/", "team:acme/area:*", "team:acme/area:DB", "human:ana", "queue:x"} {
		if _, err := ParseAddress(s); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%q accepted (%v)", s, err)
		}
	}
	if !IsAddress("team:x/#y") || IsAddress("human:x") {
		t.Error("IsAddress")
	}
	if AddrArea.String() != "area" || AddressKind(0).String() != "invalid" {
		t.Error("kind names")
	}
	if SessionAddress("acme", "ana", "s").String() != "team:acme/ana/s" || ChannelAddress("acme", "c").String() != "team:acme/#c" ||
		UserAddress("acme", "u").String() != "team:acme/@u" || AreaAddress("acme", "db").String() != "team:acme/area:db" {
		t.Error("builders")
	}
}
