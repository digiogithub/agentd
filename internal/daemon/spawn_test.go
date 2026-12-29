package daemon

import (
	"slices"
	"testing"
)

func TestFreshCommand(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"claude", "--resume", "abc", "--model", "x"}, []string{"claude", "--model", "x"}},
		{[]string{"cma", "claude", "--profile", "p", "--", "-c", "--resume=z"}, []string{"cma", "claude", "--profile", "p", "--"}},
		{[]string{"/usr/bin/claude", "-r", "id"}, []string{"/usr/bin/claude"}},
		{[]string{"codex", "resume", "id-1", "--full-auto"}, []string{"codex", "--full-auto"}},
		{[]string{"codex", "resume", "--last"}, []string{"codex"}},
		{[]string{"pando"}, []string{"pando"}},
	}
	for _, c := range cases {
		if got := FreshCommand(c.in); !slices.Equal(got, c.want) {
			t.Errorf("FreshCommand(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSpawnBase(t *testing.T) {
	for in, want := range map[string]string{"claude@web": "claude@web", "claude@web2": "claude@web", "claude@12": "claude@12", "x": "x", "api2": "api"} {
		if got := spawnBase(in); got != want {
			t.Errorf("spawnBase(%q) = %q, want %q", in, got, want)
		}
	}
}
