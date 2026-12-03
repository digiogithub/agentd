package fake

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// fakeAsk is a cross ask of a fake team with this user's role in it.
type fakeAsk struct {
	Role string
	Info team.AskInfo
}

// TeamAskCall is one recorded ask action ("answer", "confirm", "forward").
type TeamAskCall struct {
	HostID, Team, Op, Ask string
	Decision, Text, To    string
}

// SeedTeamAsk adds (or replaces, same ask id and role) a cross ask of a
// seeded team; role is backend.AskRoleReviewer or AskRoleOwner. The fake
// never signs: it records the decision and moves the ask along the states of
// the design (§10).
func (f *Fake) SeedTeamAsk(hostID, teamName, role string, a team.AskInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, teamName)
	if err != nil {
		return err
	}
	a.Team = t.st.Team
	x := f.extrasLocked(t)
	for i, o := range x.hubAsks {
		if o.Info.Ask == a.Ask && o.Role == role {
			x.hubAsks = slices.Delete(x.hubAsks, i, i+1)
			break
		}
	}
	x.hubAsks = append(x.hubAsks, fakeAsk{Role: role, Info: a})
	f.publishLocked()
	return nil
}

// FailTeamAsk makes the next ask action (answer, confirm, forward) fail with
// err once (nil clears it).
func (f *Fake) FailTeamAsk(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teamBoard.askErr = err
}

// TeamAskCalls returns the recorded ask actions.
func (f *Fake) TeamAskCalls() []TeamAskCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teamBoard.askCalls)
}

func waitingFor(role, state string) bool {
	return backend.HostAsk{Role: role, AskInfo: team.AskInfo{State: state}}.WaitingForMe()
}

func (f *Fake) waitingAsksLocked(t *fakeTeam) []backend.HostAsk {
	var out []backend.HostAsk
	for _, a := range f.extrasLocked(t).hubAsks {
		if waitingFor(a.Role, a.Info.State) {
			out = append(out, backend.HostAsk{Role: a.Role, AskInfo: a.Info})
		}
	}
	slices.SortStableFunc(out, func(a, b backend.HostAsk) int { return strings.Compare(a.Created, b.Created) })
	return out
}

// TeamAsks implements backend.Backend. A reviewer's view blanks the owner's
// confirm text, as the hub does.
func (f *Fake) TeamAsks(ctx context.Context, hostID, teamName, role string, states []string) ([]team.AskInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, teamName)
	if err != nil {
		return nil, err
	}
	out := []team.AskInfo{}
	for _, a := range f.extrasLocked(t).hubAsks {
		if a.Role != role || len(states) > 0 && !slices.Contains(states, a.Info.State) {
			continue
		}
		info := a.Info
		if role == backend.AskRoleReviewer {
			info.ConfirmText, info.PreText = "", ""
		}
		out = append(out, info)
	}
	return out, nil
}

// askAction is the shared part of the three ask actions: record, permission,
// injected failure and the ask lookup. f.mu held; returns the stored ask.
func (f *Fake) askActionLocked(call TeamAskCall, role string, state ...string) (*fakeTeam, *fakeAsk, error) {
	f.teamBoard.askCalls = append(f.teamBoard.askCalls, call)
	if err := f.allowTeamLocked(call.HostID); err != nil {
		return nil, nil, err
	}
	if err := f.teamBoard.askErr; err != nil {
		f.teamBoard.askErr = nil
		return nil, nil, err
	}
	t, err := f.teamLocked(call.HostID, call.Team)
	if err != nil {
		return nil, nil, err
	}
	x := f.extrasLocked(t)
	for i := range x.hubAsks {
		a := &x.hubAsks[i]
		if a.Info.Ask != call.Ask || a.Role != role {
			continue
		}
		if !slices.Contains(state, a.Info.State) {
			return nil, nil, proto.Errorf(proto.CodeConflict, "ask %s is %s", call.Ask, a.Info.State)
		}
		return t, a, nil
	}
	return nil, nil, proto.Errorf(proto.CodeNotFound, "no ask %q", call.Ask)
}

// TeamAskAnswer implements backend.Backend.
func (f *Fake) TeamAskAnswer(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, a, err := f.askActionLocked(TeamAskCall{HostID: hostID, Team: teamName, Op: "answer", Ask: ask, Decision: decision, Text: text},
		backend.AskRoleReviewer, team.AskPendingReviewer)
	if err != nil {
		return nil, err
	}
	if decision != team.DecisionApprove && decision != team.DecisionChanges && decision != team.DecisionReject {
		return nil, proto.Errorf(proto.CodeInvalid, "review decision %q", decision)
	}
	a.Info.State = team.AskPendingOwner
	a.Info.ReviewText = text
	a.Info.Review = &team.SignedReview{ReviewStatement: team.ReviewStatement{Team: a.Info.Team, Ask: ask, QHash: a.Info.QHash,
		Reviewer: "fake", Decision: decision, Text: team.TextHash(text), Expires: a.Info.Expires}}
	f.publishLocked()
	return &proto.TeamAskStateResult{Ask: ask, State: a.Info.State}, nil
}

// TeamAskConfirm implements backend.Backend.
func (f *Fake) TeamAskConfirm(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, a, err := f.askActionLocked(TeamAskCall{HostID: hostID, Team: teamName, Op: "confirm", Ask: ask, Decision: decision, Text: text},
		backend.AskRoleOwner, team.AskPendingOwner, team.AskPendingOwnerPre)
	if err != nil {
		return nil, err
	}
	if decision != team.DecisionConfirm && decision != team.DecisionReject {
		return nil, proto.Errorf(proto.CodeInvalid, "confirm decision %q", decision)
	}
	switch {
	case decision == team.DecisionReject:
		a.Info.State = team.AskRejected
	case a.Info.State == team.AskPendingOwnerPre:
		a.Info.State, a.Info.PreText = team.AskPendingReviewer, text
	default:
		a.Info.State, a.Info.ConfirmText = team.AskConfirmed, text
	}
	f.publishLocked()
	return &proto.TeamAskStateResult{Ask: ask, State: a.Info.State}, nil
}

// TeamAskForward implements backend.Backend: the ask is cancelled and a new
// one opened to the new reviewer, waiting for its review.
func (f *Fake) TeamAskForward(ctx context.Context, hostID, teamName, ask, to string) (*proto.TeamAskResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, a, err := f.askActionLocked(TeamAskCall{HostID: hostID, Team: teamName, Op: "forward", Ask: ask, To: to},
		backend.AskRoleOwner, team.AskPendingOwner, team.AskPendingOwnerPre, team.AskPendingReviewer)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(to, "@") && !strings.HasPrefix(to, "area:") {
		return nil, proto.Errorf(proto.CodeInvalid, "to must be @user or area:<area>")
	}
	a.Info.State = team.AskCancelled
	f.teamBoard.askSeq++
	id := "fwd" + strconv.Itoa(f.teamBoard.askSeq)
	n := a.Info
	n.Ask, n.To, n.State = id, to, team.AskPendingReviewer
	n.Review, n.ReviewText, n.Confirm, n.ConfirmText, n.Pre, n.PreText = nil, "", nil, "", nil, ""
	x := f.extrasLocked(t)
	x.hubAsks = append(x.hubAsks, fakeAsk{Role: backend.AskRoleOwner, Info: n})
	f.publishLocked()
	return &proto.TeamAskResult{Team: teamName, Ask: id, QHash: n.QHash, Expires: n.Expires, State: n.State}, nil
}
