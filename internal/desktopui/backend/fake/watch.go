package fake

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// fakeWatch is agentd-watch on one host (f.mu guards it). A host without one
// has a daemon that does not serve op watch.
type fakeWatch struct {
	off     bool // the service is not running
	sources []proto.WatchSourceInfo
	subs    []proto.WatchSubInfo
	calls   []proto.WatchArgs
	next    int
}

func (f *Fake) seedWatch(now time.Time) {
	cmd := func(every int, argv ...string) proto.WatchSourceDef {
		return proto.WatchSourceDef{Type: proto.WatchTypeExec, Cmd: argv, Cwd: "/home/jose/src/webapp", EverySec: every, Emit: proto.WatchEmitLines}
	}
	f.watches = map[string]*fakeWatch{
		"estudio": {next: 3,
			sources: []proto.WatchSourceInfo{
				{Name: "agentd", State: "approved", Hash: "h0", Def: proto.WatchSourceDef{Type: "agentd"}},
				{Name: "errores-web", State: "approved", Hash: "h1", ProposedBy: "claude@webapp", Def: cmd(60, "./scripts/errores.sh"), Running: true, LastRun: now.Add(-20 * time.Second), Events: 42, Subs: 1},
				{Name: "correo-soporte", State: "approved", Hash: "h2", ProposedBy: "human:jose", Running: true, Down: true, LastError: "imap: login: authentication failed", LastRun: now.Add(-3 * time.Minute), Subs: 1,
					Def: proto.WatchSourceDef{Type: proto.WatchTypeExt, Ext: "imap", EverySec: 60, Options: map[string]string{"server": "mail.example.com", "user": "soporte@example.com", "password": "${env:IMAP_PASSWORD}"}}},
				{Name: "cola-trabajos", State: "pending", Hash: "h3", ProposedBy: "claude@docs", Def: cmd(30, "./scripts/cola.sh", "--json")},
			},
			subs: []proto.WatchSubInfo{
				{ID: "w1", Session: "claude@webapp", Source: "errores-web", Match: "ERROR|panic", State: "active", ExpiresAt: now.Add(6 * 24 * time.Hour), Matched: 7, Unread: 2, Oldest: now.Add(-9 * time.Minute)},
				{ID: "w2", Session: "claude@docs", Source: "correo-soporte", State: "paused", Reason: "by the user", ExpiresAt: now.Add(48 * time.Hour)},
			}},
		"nube": {off: true},
	}
}

func (f *Fake) watchBoard(h backend.Host) *backend.HostWatch {
	w := f.watches[h.ID]
	if w == nil || !h.Allows(backend.CapWatch) {
		return nil
	}
	if w.off {
		return &backend.HostWatch{}
	}
	return &backend.HostWatch{Linked: true, Sources: slices.Clone(w.sources), Subs: slices.Clone(w.subs)}
}

// WatchCalls are the recorded Watch calls of a host.
func (f *Fake) WatchCalls(hostID string) []proto.WatchArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.watches[hostID].calls)
}

// ChangeWatchProposal makes the proposal of a source another one.
func (f *Fake) ChangeWatchProposal(hostID, source, hash string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.watches[hostID].sources {
		if s := &f.watches[hostID].sources[i]; s.Name == source {
			s.Hash = hash
		}
	}
	f.publishLocked()
}

// WatchRefresh implements backend.Backend.
func (f *Fake) WatchRefresh(string) {}

// Watch implements backend.Backend.
func (f *Fake) Watch(_ context.Context, hostID string, a proto.WatchArgs) (proto.WatchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var r proto.WatchResult
	h, w := f.hostLocked(hostID), f.watches[hostID]
	if h == nil || w == nil {
		return r, proto.Errorf(proto.CodeInvalid, "unknown op %q", proto.OpWatch)
	}
	if !h.st.Host.Allows(backend.CapWatch) || h.st.Host.Relay != nil && a.Action == proto.WatchSourceAdd {
		return r, proto.Errorf(proto.CodeForbidden, "watch: not allowed over the relay")
	}
	if w.off {
		return r, proto.Errorf(proto.CodeNotReady, "watch: the agentd-watch service is not running")
	}
	w.calls = append(w.calls, a)
	si := slices.IndexFunc(w.sources, func(s proto.WatchSourceInfo) bool { return s.Name == a.Source })
	bi := slices.IndexFunc(w.subs, func(s proto.WatchSubInfo) bool { return s.ID == a.ID })
	noSource := proto.Errorf(proto.CodeNotFound, "watch: no source %q", a.Source)
	defer f.publishLocked()
	switch a.Action {
	case proto.WatchExts:
		r.Exts = []proto.WatchExtInfo{
			{Name: "gmail", Summary: "New Gmail messages that match a search", Options: []proto.WatchExtOption{{Name: "query", Help: "Gmail search", Default: "in:inbox is:unread"}}},
			{Name: "imap", Summary: "New mail of an IMAP mailbox", Options: []proto.WatchExtOption{{Name: "server", Help: "HOST or HOST:PORT", Required: true}, {Name: "password", Required: true, Secret: true}}},
		}
	case proto.WatchSourceShow:
		if si < 0 {
			return r, noSource
		}
		s := w.sources[si]
		s.Review = fmt.Sprintf("%s quiere crear la fuente «%s». Se ejecutará sin supervisión, con tus permisos, aunque el agente se cierre.\n\nComando: %s\nDirectorio: %s\nFrecuencia: cada %ds\n\nHuella: %s. Si cambia algo, se volverá a preguntar.",
			s.ProposedBy, s.Name, strings.Join(s.Def.Cmd, " "), s.Def.Cwd, s.Def.EverySec, s.Hash)
		r.Sources = []proto.WatchSourceInfo{s}
	case proto.WatchSourceApprove, proto.WatchSourceReject:
		if si < 0 {
			return r, noSource
		}
		s := &w.sources[si]
		if s.State != "pending" || a.Hash != s.Hash {
			return r, proto.Errorf(proto.CodeConflict, "watch: the proposal of source %q changed; look at it again", a.Source)
		}
		if s.State = "approved"; a.Action == proto.WatchSourceReject {
			s.State = "rejected"
		}
	case proto.WatchSourceAdd:
		w.sources = append(w.sources, proto.WatchSourceInfo{Name: a.Source, State: "approved", ProposedBy: "human:jose", Hash: "n", Def: *a.Def})
		r.Note = "approved"
	case proto.WatchSourceRm:
		if si < 0 {
			return r, noSource
		}
		w.sources = slices.Delete(w.sources, si, si+1)
		w.subs = slices.DeleteFunc(w.subs, func(s proto.WatchSubInfo) bool { return s.Source == a.Source })
	case proto.WatchAdd:
		s := proto.WatchSubInfo{ID: fmt.Sprintf("w%d", w.next), Session: a.Session, Source: a.Source, Match: a.Match, Once: a.Once, State: "active", ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}
		w.next++
		w.subs = append(w.subs, s)
		r.Subs = []proto.WatchSubInfo{s}
	case proto.WatchTest:
		r.Seen, r.Matched, r.Samples = 5, 1, []string{"ERROR base de datos no disponible"}
	case proto.WatchPause, proto.WatchResume, proto.WatchRenew, proto.WatchRm:
		if bi < 0 {
			return r, proto.Errorf(proto.CodeNotFound, "watch: no subscription %q", a.ID)
		}
		switch a.Action {
		case proto.WatchPause:
			w.subs[bi].State, w.subs[bi].Reason = "paused", "by the user"
		case proto.WatchResume:
			w.subs[bi].State, w.subs[bi].Reason = "active", ""
		case proto.WatchRenew:
			w.subs[bi].ExpiresAt = time.Now().Add(7 * 24 * time.Hour)
		default:
			w.subs = slices.Delete(w.subs, bi, bi+1)
		}
	}
	return r, nil
}
