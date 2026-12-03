package team

import (
	"regexp"
	"strings"
	"testing"
)

func TestSecretFilter(t *testing.T) {
	f := NewSecretFilter("tok-0123456789abcdef", []string{
		"API_KEY=supersecretvalue1", "SHORT_TOKEN=abc", "HOME=/home/very/long/path/name", "db_password=hunter2hunter2",
	}, []*regexp.Regexp{regexp.MustCompile(`ACME-[0-9]{6}`)})
	blocked := []string{
		"my token is tok-0123456789abcdef",
		"key supersecretvalue1 here",
		"pw hunter2hunter2",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nabc",
		"-----BEGIN PRIVATE KEY-----",
		"aws AKIAABCDEFGHIJKLMNOP",
		"gh ghp_" + strings.Repeat("a", 36),
		"slack xoxb-1234567890-abc",
		"openai sk-" + strings.Repeat("A", 24),
		"claude sk-ant-api03-" + strings.Repeat("b", 24),
		"google AIza" + strings.Repeat("c", 35),
		"internal ACME-123456",
	}
	for _, b := range blocked {
		if !f.Blocked(b) {
			t.Errorf("not blocked: %q", b)
		}
	}
	for _, ok := range []string{"hello abc", "path /home/very/long/path/name", "the sk- prefix", "ACME-12"} {
		if f.Blocked(ok) {
			t.Errorf("blocked: %q", ok)
		}
	}
	var zero *SecretFilter
	if !zero.Blocked("AKIAABCDEFGHIJKLMNOP") || zero.Blocked("hi") {
		t.Fatal("nil filter must check the built-ins only")
	}
}

func TestChannelRules(t *testing.T) {
	b := RosterBody{Members: []Member{{User: "ana", Role: RoleAdmin}, {User: "beto", Role: RoleMember}, {User: "cora", Role: RoleObserver}},
		Channels: []Channel{
			{Name: "all"},
			{Name: "ops", Members: []string{"ana"}, Observers: []string{"beto"}},
			{Name: "ro", Members: []string{"*"}, Post: []string{"ana"}},
			{Name: "ice", Frozen: true},
		}}
	for _, c := range []struct {
		user, ch   string
		read, post bool
	}{
		{"beto", "all", true, true},
		{"cora", "all", true, false}, // observer role never posts
		{"beto", "ops", true, false}, // channel observer
		{"cora", "ops", false, false},
		{"beto", "ro", true, false},
		{"ana", "ro", true, true},
		{"ana", "ice", true, false},
		{"ana", "nope", false, false},
	} {
		ch, ok := b.ChannelByName(c.ch)
		read := ok && ch.CanRead(c.user)
		if read != c.read || b.CanPost(c.user, c.ch) != c.post {
			t.Errorf("%s in #%s: read %v post %v", c.user, c.ch, read, b.CanPost(c.user, c.ch))
		}
	}
}
