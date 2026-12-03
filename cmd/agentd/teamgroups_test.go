package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
)

func TestPrintTeamGroups(t *testing.T) {
	var b strings.Builder
	_ = printTeamGroups(&b, proto.TeamGroupsResult{Team: "acme"})
	if !strings.Contains(b.String(), "no groups") || !strings.Contains(b.String(), "CLI never signs") {
		t.Fatalf("empty: %q", b.String())
	}
	b.Reset()
	res := proto.TeamGroupsResult{Team: "acme", RosterVersion: 3,
		Self: proto.TeamGroupSelf{User: "ana", Groups: []string{"backend"}, Pending: []string{"ops"}},
		Groups: []proto.TeamGroup{
			{Name: "backend", Display: "Backend", Join: "open", Owners: []string{"ana"}, Members: []string{"ana", "beto"}, Pinned: []string{"ana"}},
			{Name: "ops", Join: "approval", Owners: []string{"cris"}, Members: []string{"cris"},
				Pending: []proto.TeamGroupRequest{{User: "ana"}}},
			{Name: "misc", Join: "closed"},
		}}
	_ = printTeamGroups(&b, res)
	out := b.String()
	for _, want := range []string{"* backend", "? ops", "  misc", "ana,beto", "approval", "Ajustes > Equipos > Grupos"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestBoardArgs(t *testing.T) {
	a, err := boardArgs("acme", "", true)
	if err != nil || a.Scope != proto.TeamBoardScopeTeam || a.Team != "acme" || a.Group != "" {
		t.Fatalf("all: %+v %v", a, err)
	}
	a, err = boardArgs("", "backend", false)
	if err != nil || a.Group != "backend" || a.Scope != "" {
		t.Fatalf("group: %+v %v", a, err)
	}
	if _, err = boardArgs("", "x", true); err == nil {
		t.Fatal("--group with --all must fail")
	}
}

func TestTeamGroupFlags(t *testing.T) {
	if teamAddCmd().Flags().Lookup("group") == nil {
		t.Error("team add lacks --group")
	}
	if teamBoardCmd().Flags().Lookup("all") == nil || teamBoardCmd().Flags().Lookup("group") == nil {
		t.Error("team board lacks --group/--all")
	}
	leave := teamLeaveCmd()
	var out bytes.Buffer
	leave.SetOut(&out)
	leave.SetErr(&out)
	leave.SetArgs([]string{"codex@a"})
	if err := leave.Execute(); err == nil || !strings.Contains(err.Error(), "--group is required") {
		t.Errorf("leave without --group: %v", err)
	}
	if g := groupSuffix("backend"); g != ", group backend" || groupSuffix("") != "" {
		t.Errorf("groupSuffix %q", g)
	}
}
