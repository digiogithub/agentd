package hub

// Team groups (design docs/design/team-channels.md §18; story AGED-US-0070).
//
// The hub stores the group ledger (hubstore v6), accepts member-signed group
// statements after verifying them with team.GroupState against the roster
// head (§18.4), distributes the ledger (group_ledger) and the effective state
// (groups), and announces every accepted entry with the group event. A
// roster version refolds the state from scratch: entries of removed members
// are purged first, and a chain the new head truncates (a member re-added
// with a higher since) loses its entries from the broken one on, so the
// user's chain restarts where the fold says it does.
//
// Locking: groupHub.mu guards the folded state. It is never taken while
// Server.mu, chanState.mu, boardState.mu or the lease lock is held, and no
// other server lock is taken while it is held (only the store and the bus);
// callers that need group answers under another lock compute them first.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// groupRateWindow is the window of team.MaxGroupStatementsHr.
const groupRateWindow = time.Hour

// groupHub is the folded group state (nil before the genesis roster).
type groupHub struct {
	mu sync.Mutex
	gs *team.GroupState
}

// withGroups runs f with the group state (nil before the genesis). f must
// not take another server lock.
func (s *Server) withGroups(f func(gs *team.GroupState)) {
	s.grp.mu.Lock()
	defer s.grp.mu.Unlock()
	f(s.grp.gs)
}

// groupErr turns a team group error into a coded error ("invalid" when the
// error has no group code).
func groupErr(op string, err error) error {
	code := team.GroupErrorCode(err)
	if code == "" {
		code = proto.CodeInvalid
	}
	return proto.Errorf(code, "%s: %v", op, err)
}

func ledgerEntry(r hubstore.LedgerRow) (team.LedgerEntry, error) {
	var st team.SignedGroupStatement
	if err := json.Unmarshal(r.Statement, &st); err != nil {
		return team.LedgerEntry{}, err
	}
	return team.LedgerEntry{LSeq: r.LSeq, SignedGroupStatement: st}, nil
}

// refoldGroups recomputes the state from the roster head body b and the
// stored ledger (Open and every accepted roster version). It purges the
// entries of users b does not list and truncates the chains the fold
// rejects. changed reports whether the effective groups differ from before.
func (s *Server) refoldGroups(ctx context.Context, b *team.RosterBody) (changed bool, err error) {
	s.grp.mu.Lock()
	defer s.grp.mu.Unlock()
	users, err := s.store.LedgerUsers(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range users {
		if _, ok := b.MemberByUser(u); ok {
			continue
		}
		n, err := s.store.DeleteLedgerUser(ctx, u)
		if err != nil {
			return false, err
		}
		s.log.Info("hub: group ledger purged", "user", u, "entries", n)
		s.auditf("group_ledger_purged", map[string]any{"user": u, "entries": n, "reason": "removed"})
	}
	var gs *team.GroupState
	for attempt := 0; ; attempt++ {
		rows, _, err := s.store.Ledger(ctx, 0, 0)
		if err != nil {
			return false, err
		}
		entries := make([]team.LedgerEntry, 0, len(rows))
		cut := map[string]uint64{} // user -> first lseq to drop
		for _, r := range rows {
			e, err := ledgerEntry(r)
			if err != nil || e.User != r.User {
				if _, ok := cut[r.User]; !ok {
					cut[r.User] = r.LSeq
				}
				continue
			}
			entries = append(entries, e)
		}
		gs = team.FoldGroups(b, entries)
		for _, p := range gs.Problems() {
			if at, ok := cut[p.User]; !ok || p.LSeq < at {
				cut[p.User] = p.LSeq
			}
		}
		if len(cut) == 0 || attempt == 3 {
			break
		}
		for u, from := range cut {
			n, err := s.store.DeleteLedgerFrom(ctx, u, from)
			if err != nil {
				return false, err
			}
			s.log.Warn("hub: group ledger chain truncated", "user", u, "from_lseq", from, "entries", n)
			s.auditf("group_ledger_purged", map[string]any{"user": u, "entries": n, "from_lseq": from, "reason": "chain"})
		}
	}
	if old := s.grp.gs; old != nil {
		ob, _ := json.Marshal(old.Groups())
		nb, _ := json.Marshal(gs.Groups())
		changed = string(ob) != string(nb)
	}
	s.grp.gs = gs
	return changed, nil
}

// loadGroups folds the stored ledger at Open.
func (s *Server) loadGroups(ctx context.Context) error {
	b := s.head()
	if b == nil {
		return nil
	}
	_, err := s.refoldGroups(ctx, b)
	return err
}

// groupsRoster applies an accepted roster version: refold, and the group
// event {type: roster} when the effective groups changed.
func (s *Server) groupsRoster(ctx context.Context, b *team.RosterBody) {
	changed, err := s.refoldGroups(ctx, b)
	if err != nil {
		s.log.Error("hub: refold groups", "err", err)
		return
	}
	if changed {
		s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventGroup}}, team.GroupEvent{Type: team.GroupEventRoster})
	}
}

func (s *Server) groupsDispatch(ctx context.Context, c caller, req proto.Request) (any, bool, error) {
	switch req.Op {
	case team.OpGroups:
		out, err := s.groups(c)
		return out, true, err
	case team.OpGroupLedger:
		var a team.GroupLedgerArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, true, err
		}
		out, err := s.groupLedger(ctx, c, a)
		return out, true, err
	case team.OpGroupStatement:
		var a team.GroupStatementArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, true, err
		}
		out, err := s.groupStatement(ctx, c, a)
		return out, true, err
	}
	return nil, false, nil
}

func (s *Server) groups(c caller) (team.GroupsResult, error) {
	if _, _, err := s.member(c); err != nil {
		return team.GroupsResult{}, err
	}
	var res team.GroupsResult
	var ok bool
	s.withGroups(func(gs *team.GroupState) {
		if gs != nil {
			res, ok = gs.Result(c.user), true
		}
	})
	if !ok {
		return res, proto.Errorf(proto.CodeNotReady, "groups: the team has no roster yet")
	}
	return res, nil
}

func (s *Server) groupLedger(ctx context.Context, c caller, a team.GroupLedgerArgs) (team.GroupLedgerResult, error) {
	if _, _, err := s.member(c); err != nil {
		return team.GroupLedgerResult{}, err
	}
	rows, more, err := s.store.Ledger(ctx, a.AfterLSeq, team.MaxLedgerFetch)
	if err != nil {
		return team.GroupLedgerResult{}, err
	}
	head, err := s.store.LedgerHead(ctx)
	if err != nil {
		return team.GroupLedgerResult{}, err
	}
	res := team.GroupLedgerResult{Entries: make([]team.LedgerEntry, 0, len(rows)), Head: head, More: more}
	for _, r := range rows {
		e, err := ledgerEntry(r)
		if err != nil {
			s.log.Error("hub: bad stored ledger entry", "lseq", r.LSeq, "err", err)
			continue
		}
		res.Entries = append(res.Entries, e)
	}
	return res, nil
}

// groupStatement accepts one app-signed statement (§18.4): the signer is the
// tunnel's user, GroupState.Check with the current time, the rate limit,
// then the next lseq, the audit entry and the group event.
func (s *Server) groupStatement(ctx context.Context, c caller, a team.GroupStatementArgs) (team.GroupStatementResult, error) {
	const op = "group_statement"
	if _, _, err := s.member(c); err != nil {
		return team.GroupStatementResult{}, err
	}
	st := a.Statement
	refused := func(err error) (team.GroupStatementResult, error) {
		code := proto.CodeOf(err)
		s.log.Info("hub: group statement refused", "user", c.user, "type", st.Kind, "group", st.Group, "code", code)
		s.auditf("group_statement_refused", map[string]any{"user": c.user, "host": c.host, "type": st.Kind,
			"group": st.Group, "seq": st.Seq, "code": code})
		return team.GroupStatementResult{}, err
	}
	if st.User != c.user {
		return refused(proto.Errorf(proto.CodeForbidden, "%s: the statement is signed for %q, not for this member", op, st.User))
	}
	if st.Team != s.team {
		return refused(proto.Errorf(proto.CodeInvalid, "%s: the statement is for another team", op))
	}
	now := s.now()
	var (
		res     team.GroupStatementResult
		failure error
	)
	s.withGroups(func(gs *team.GroupState) {
		if gs == nil {
			failure = proto.Errorf(proto.CodeNotReady, "%s: the team has no roster yet", op)
			return
		}
		n, err := s.store.CountLedgerSince(ctx, c.user, now.Add(-groupRateWindow))
		if err != nil {
			failure = err
			return
		}
		if n >= team.MaxGroupStatementsHr {
			failure = proto.Errorf(proto.CodeBusy, "%s: at most %d group statements per member and hour", op, team.MaxGroupStatementsHr)
			return
		}
		state, err := gs.Check(st, now)
		if err != nil {
			failure = groupErr(op, err)
			return
		}
		raw, err := json.Marshal(st)
		if err != nil {
			failure = err
			return
		}
		lseq, err := s.store.AppendLedger(ctx, st.User, st.Seq, st.Hash(), raw, team.MaxLedgerEntries)
		switch {
		case errors.Is(err, hubstore.ErrConflict):
			failure = proto.Errorf(proto.CodeConflict, "%s: %v", op, err)
			return
		case errors.Is(err, hubstore.ErrInvalid):
			failure = proto.Errorf(proto.CodeInvalid, "%s: the group ledger is full (%d entries)", op, team.MaxLedgerEntries)
			return
		case err != nil:
			failure = err
			return
		}
		if got, err := gs.Append(team.LedgerEntry{LSeq: lseq, SignedGroupStatement: st}, now); err != nil || got != state {
			// Cannot happen after Check under the same lock; the stored
			// ledger stays the truth and the next refold reads it.
			s.log.Error("hub: group state append after check", "lseq", lseq, "err", err)
		}
		res = team.GroupStatementResult{LSeq: lseq, Type: st.Kind, Group: st.Group, User: st.User, Member: st.Member, State: state}
	})
	if failure != nil {
		if proto.CodeOf(failure) == "" {
			return team.GroupStatementResult{}, failure
		}
		return refused(failure)
	}
	s.log.Info("hub: group statement accepted", "user", c.user, "lseq", res.LSeq, "type", res.Type, "group", res.Group, "state", res.State)
	fields := map[string]any{"user": c.user, "host": c.host, "lseq": res.LSeq, "type": res.Type, "group": res.Group,
		"seq": st.Seq, "kid": st.KID, "state": res.State}
	if res.Member != "" {
		fields["member"] = res.Member
	}
	s.auditf("group_statement", fields)
	s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventGroup}}, team.GroupEvent{LSeq: res.LSeq, Type: res.Type,
		Group: res.Group, User: res.User, Member: res.Member, State: res.State})
	switch res.State {
	case team.GroupStateLeft, team.GroupStateDissolved:
		if b := s.head(); b != nil {
			s.pruneJoins(ctx, b) // the leaver's sessions lose the group and its channels
		}
	}
	s.boardSchedule() // visibility follows memberships
	return res, nil
}
