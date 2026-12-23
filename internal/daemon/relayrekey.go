package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// Host key rotation (op relay rekey_*; humans on the socket only, relayGate
// never lets a device reach these actions). The relay host key is also the
// member daemon's identity on every team hub, and a hub only lets a pending
// host propose a genesis roster, so a rotation must not leave the team: the
// next key is prepared first, an admin app adds it to this member's hosts in
// every roster while the current key still links, and only then the daemon
// swaps the keys in place (relay link and team links restarted, sessions
// untouched). The replaced key is kept in host_key.prev.json for a rollback
// by hand until the owner deletes it.

const (
	relayHostKeyNextFileName = "host_key.next.json"
	relayHostKeyPrevFileName = "host_key.prev.json"
)

// relayKeyB64 is a host key as roster hosts[].key lists it.
func relayKeyB64(k relaywire.HostKey) string { return team.EncodeB64(k.DH.Public) }

// relayNextKey reads the prepared key (ok false when there is none).
func (s *Server) relayNextKey() (relaywire.HostKey, os.FileInfo, bool, error) {
	if err := s.relayInit(); err != nil {
		return relaywire.HostKey{}, nil, false, err
	}
	s.relay.mu.Lock()
	dir := s.relay.dir
	s.relay.mu.Unlock()
	p := filepath.Join(dir, relayHostKeyNextFileName)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return relaywire.HostKey{}, nil, false, nil
	}
	if err != nil {
		return relaywire.HostKey{}, nil, false, err
	}
	var k relaywire.HostKey
	if err := json.Unmarshal(b, &k); err != nil {
		return relaywire.HostKey{}, nil, false, fmt.Errorf("relay: %s: %w", relayHostKeyNextFileName, err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		return relaywire.HostKey{}, nil, false, err
	}
	return k, fi, true, nil
}

// teamNextHostKey is the prepared key for team_status ("" when none).
func (s *Server) teamNextHostKey() string {
	k, _, ok, err := s.relayNextKey()
	if err != nil || !ok {
		return ""
	}
	return relayKeyB64(k)
}

// relayRekeyInfo builds the rotation state; prev is the key the last commit
// replaced, checked in the rosters when known.
func (s *Server) relayRekeyInfo() (proto.RelayRekeyInfo, error) {
	if err := s.relayInit(); err != nil {
		return proto.RelayRekeyInfo{}, err
	}
	r := &s.relay
	r.mu.Lock()
	cur, dir, devices := r.key, r.dir, len(r.devices)
	r.mu.Unlock()
	info := proto.RelayRekeyInfo{HostKey: relayKeyB64(cur), Route: cur.Route(), Devices: devices}
	next, fi, ok, err := s.relayNextKey()
	if err != nil {
		return info, err
	}
	if ok {
		info.NextHostKey, info.NextRoute, info.PreparedAt = relayKeyB64(next), next.Route(), fi.ModTime().UTC()
	}
	prevKey := ""
	if b, err := os.ReadFile(filepath.Join(dir, relayHostKeyPrevFileName)); err == nil {
		var pk relaywire.HostKey
		if json.Unmarshal(b, &pk) == nil {
			info.PrevKept, prevKey = true, relayKeyB64(pk)
		}
	}
	for _, l := range s.teamLinksSorted() {
		l.mu.Lock()
		t := proto.RelayRekeyTeam{Team: l.name, User: l.link.User, State: l.state}
		chain := l.chain
		l.mu.Unlock()
		if chain != nil {
			body := chain.Head().Body
			if info.NextHostKey != "" {
				m, ok := body.MemberByHostKey(info.NextHostKey)
				t.NextListed = ok && m.User == t.User
			}
			if prevKey != "" {
				_, t.PrevListed = body.MemberByHostKey(prevKey)
			}
		}
		info.Teams = append(info.Teams, t)
	}
	return info, nil
}

func (s *Server) teamLinksSorted() []*teamLink {
	s.team.mu.Lock()
	links := make([]*teamLink, 0, len(s.team.links))
	for _, l := range s.team.links {
		links = append(links, l)
	}
	s.team.mu.Unlock()
	sort.Slice(links, func(i, j int) bool { return links[i].name < links[j].name })
	return links
}

// relayRekey serves the rekey_* actions of op relay.
func (s *Server) relayRekey(a proto.RelayArgs) (proto.RelayResult, error) {
	s.relayRekeyMu.Lock()
	defer s.relayRekeyMu.Unlock()
	switch a.Action {
	case proto.RelayRekeyPrepare:
		if _, _, ok, err := s.relayNextKey(); err != nil {
			return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
		} else if !ok {
			k, err := relaywire.GenerateHostKey()
			if err != nil {
				return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
			}
			kb, _ := json.Marshal(k)
			s.relay.mu.Lock()
			dir := s.relay.dir
			s.relay.mu.Unlock()
			if err := writeFile0600(filepath.Join(dir, relayHostKeyNextFileName), kb); err != nil {
				return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
			}
			s.relayAudit("rekey_prepare", map[string]any{"next_route": k.Route()})
			s.Log.Info("relay: next host key prepared", "next_route", k.Route())
		}
	case proto.RelayRekeyStatus:
	case proto.RelayRekeyCancel:
		s.relay.mu.Lock()
		dir := s.relay.dir
		s.relay.mu.Unlock()
		err := os.Remove(filepath.Join(dir, relayHostKeyNextFileName))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
		}
		if err == nil {
			s.relayAudit("rekey_cancel", nil)
			s.Log.Info("relay: prepared host key dropped")
		}
	case proto.RelayRekeyCommit:
		return s.relayRekeyCommit(a.Force)
	}
	info, err := s.relayRekeyInfo()
	if err != nil {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
	}
	return proto.RelayResult{Rekey: &info}, nil
}

// relayRekeyCommit swaps the keys and relinks the relay and every team.
func (s *Server) relayRekeyCommit(force bool) (proto.RelayResult, error) {
	info, err := s.relayRekeyInfo()
	if err != nil {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
	}
	if info.NextHostKey == "" {
		return proto.RelayResult{}, proto.Errorf(proto.CodeConflict, "relay: no prepared host key (run rekey_prepare first)")
	}
	if !force {
		var missing []string
		for _, t := range info.Teams {
			if !t.NextListed {
				missing = append(missing, t.Team)
			}
		}
		if len(missing) > 0 {
			return proto.RelayResult{}, proto.Errorf(proto.CodeConflict,
				"relay: the roster of team(s) %v does not list the next host key yet: add it to this host's member in an admin app first (or force, and that team refuses this host until a roster lists it)", missing)
		}
	}
	next, _, ok, err := s.relayNextKey()
	if err != nil || !ok {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: next key: %v", err)
	}
	r := &s.relay
	r.mu.Lock()
	cur, dir := r.key, r.dir
	r.mu.Unlock()
	cb, _ := json.Marshal(cur)
	if err := writeFile0600(filepath.Join(dir, relayHostKeyPrevFileName), cb); err != nil {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: keep the current key: %v", err)
	}
	if err := os.Rename(filepath.Join(dir, relayHostKeyNextFileName), filepath.Join(dir, relayHostKeyFileName)); err != nil {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: swap keys: %v", err)
	}
	// In place: the relay link registers the new route, device tunnels of the
	// old route close, and every team link reconnects with the new static key.
	s.stopRelay()
	r.mu.Lock()
	r.key = next
	r.state, r.lastErr = relayStateOff, ""
	r.mu.Unlock()
	s.startRelay()
	for _, l := range s.teamLinksSorted() {
		l.stop()
		s.teamMaybeStart(l)
	}
	s.relayAudit("rekey_commit", map[string]any{"route": next.Route(), "prev_route": cur.Route(), "force": force})
	s.Log.Info("relay: host key rotated", "route", next.Route(), "prev_route", cur.Route(), "force", force)
	info, err = s.relayRekeyInfo()
	if err != nil {
		return proto.RelayResult{}, proto.Errorf(proto.CodeInternal, "relay: %v", err)
	}
	info.Committed = true
	return proto.RelayResult{Rekey: &info}, nil
}
