package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/digiogithub/agentd/internal/chat"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/transcript"
)

// Op chat (plan docs/plans/agentd/chat-transcript_plan.md): chat entries from
// the harness's transcript file when agentd can find and read it (claude,
// codex), else from the view's transcript lines. The transcript is read
// lazily, when op chat is asked; nothing runs in the background.

// Tap timing.
const (
	chatScanUnbound = 2 * time.Second // binding attempts while unbound
	chatViewLines   = 600             // view lines used for the screen side
	chatDefaultLim  = 500
	chatRootsEvery  = time.Minute // re-reading the harness's config dirs from its processes
	chatStaleScans  = 3           // bound scans in a row where the file holds no prompt of the screen
	chatMaxProcs    = 64          // session processes whose environment is read
)

// chatScanBound: looking for a newer file (/clear) while bound (a variable
// for tests).
var chatScanBound = 10 * time.Second

// chatTap is one session's link to its transcript file.
type chatTap struct {
	mu       sync.Mutex
	format   transcript.Format
	tail     *transcript.Tail
	doc      *transcript.Doc
	lastScan time.Time
	failed   bool // logged once that the bound file stopped being readable
	bound    atomic.Bool
	keys     map[string]fileKeys // candidate prompt keys by path, while unbound
	roots    []string            // transcript roots of the harness (see harnessRoots)
	rootsAt  time.Time
	misses   int             // bound scans in a row the file matched none of the screen's prompts
	rejected map[string]bool // files dropped as stale: bound again only on a prompt match
}

type fileKeys struct {
	size int64
	keys []string
}

// chatFormat is the transcript format of a session's harness ("" = none).
func chatFormat(e *entry) transcript.Format {
	if e.isACP() || e.isExternal() {
		return "" // its chat is the ACP stream; an external session has none
	}
	names := []string{e.profile.Name}
	if sp := e.spec(); len(sp.Cmd) > 0 {
		names = append(names, filepath.Base(sp.Cmd[0]))
	}
	for _, n := range names {
		switch n {
		case "claude":
			return transcript.Claude
		case "codex":
			return transcript.Codex
		}
	}
	return ""
}

func (s *Server) chatOp(who caller, a proto.ChatArgs) (proto.ChatResult, error) {
	if a.Limit < 0 || a.Limit > proto.MaxChatItems {
		return proto.ChatResult{}, proto.Errorf(proto.CodeInvalid, "chat: limit must be between 0 and %d", proto.MaxChatItems)
	}
	limit := a.Limit
	if limit == 0 {
		limit = chatDefaultLim
	}
	vr, err := s.viewOp(who, proto.ViewArgs{Name: a.Name, LinesLimit: chatViewLines, Markup: true})
	if err != nil {
		return proto.ChatResult{}, err
	}
	view, ok := vr.(proto.View)
	if !ok {
		return proto.ChatResult{}, proto.Errorf(proto.CodeInternal, "chat: unexpected view")
	}
	e, err := s.lookup(a.Name)
	if err != nil {
		return proto.ChatResult{}, err
	}
	if e.isExternal() {
		return proto.ChatResult{}, errExternalNoTerminal("chat", a.Name)
	}
	if e.isACP() {
		res := proto.ChatResult{Name: a.Name, Source: proto.ChatSourceACP, Status: view.Status, Epoch: view.Epoch, Revision: view.Revision}
		return finishChat(res, e.acp.items(), a, limit)
	}
	working := view.Status == "working"
	scr := chat.FromLines(view.Lines, chat.LineOpts{HideDialog: view.Dialog != nil, Working: working})
	res := proto.ChatResult{Name: a.Name, Source: proto.ChatSourceScreen, Status: view.Status, Epoch: view.Epoch, Revision: view.Revision}
	items := scr
	if tap := s.chatTapFor(e, a.Name); tap != nil {
		if tr, format, ok := tap.items(s, e, a.Name, scr); ok {
			res.Source, res.Format = proto.ChatSourceTranscript, string(format)
			items = chat.Merge(tr, scr)
		}
	}
	return finishChat(res, items, a, limit)
}

// finishChat applies the id/limit/after/output_max/since_digest rules to the
// entries of a chat answer.
func finishChat(res proto.ChatResult, items []proto.ChatItem, a proto.ChatArgs, limit int) (proto.ChatResult, error) {
	if a.ID != "" {
		for _, it := range items {
			if it.ID == a.ID {
				res.Items = []proto.ChatItem{it}
				res.Digest = chatDigest(res)
				return res, nil
			}
		}
		return proto.ChatResult{}, proto.Errorf(proto.CodeNotFound, "chat: no entry %q in session %q", a.ID, a.Name)
	}
	if len(items) > limit {
		items, res.More = items[len(items)-limit:], true
	}
	if a.After != "" {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].ID == a.After && !items[i].Live && !items[i].Running {
				items, res.Partial, res.More = items[i+1:], true, false
				break
			}
		}
	}
	if a.OutputMax > 0 {
		items = capChatItems(items, a.OutputMax)
	}
	res.Items = items
	if res.Items == nil {
		res.Items = []proto.ChatItem{}
	}
	res.Digest = chatDigest(res)
	if a.SinceDigest != "" && a.SinceDigest == res.Digest {
		return proto.ChatResult{Name: a.Name, Source: res.Source, Format: res.Format, Status: res.Status,
			Epoch: res.Epoch, Revision: res.Revision, Digest: res.Digest, NotModified: true, Items: []proto.ChatItem{}}, nil
	}
	return res, nil
}

// capChatItems caps tool text (tail kept) and call (head kept) at n bytes.
func capChatItems(items []proto.ChatItem, n int) []proto.ChatItem {
	out := make([]proto.ChatItem, len(items))
	for i, it := range items {
		if it.Kind == proto.ChatTool || it.Kind == proto.ChatReasoning {
			if len(it.Text) > n {
				t := it.Text[len(it.Text)-n:]
				for len(t) > 0 && !utf8.RuneStart(t[0]) {
					t = t[1:]
				}
				it.Text, it.Truncated = "…"+t, true
			}
			if len(it.Call) > n {
				c := it.Call[:n]
				for len(c) > 0 && !utf8.ValidString(c) {
					c = c[:len(c)-1]
				}
				it.Call, it.Truncated = c+"…", true
			}
		}
		out[i] = it
	}
	return out
}

// chatDigest identifies an answer: "c" + 16 hex of SHA-256 over its source,
// partial flag and items.
func chatDigest(r proto.ChatResult) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(struct {
		S, F string
		P    bool
		M    bool
		I    []proto.ChatItem
	}{r.Source, r.Format, r.Partial, r.More, r.Items})
	return "c" + hex.EncodeToString(h.Sum(nil))[:16]
}

// chatTapFor returns the session's tap, creating it for a known harness.
func (s *Server) chatTapFor(e *entry, name string) *chatTap {
	f := chatFormat(e)
	if f == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chat == nil {
		e.chat = &chatTap{format: f}
	}
	return e.chat
}

// items reads what was appended to the bound file (binding it first when
// needed) and returns the decoded entries. ok is false while no file is bound.
func (t *chatTap) items(s *Server, e *entry, name string, scr []chat.Item) ([]chat.Item, transcript.Format, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	every := chatScanUnbound
	if t.tail != nil {
		every = chatScanBound
	}
	if now.Sub(t.lastScan) >= every {
		t.lastScan = now
		t.bind(s, e, name, scr)
	}
	if t.tail == nil {
		return nil, t.format, false
	}
	lines, reset, err := t.tail.Read()
	if err != nil {
		if !t.failed {
			slog.Warn("chat: transcript not readable, back to the screen", "session", name, "err", err)
		}
		t.failed = true
		s.chatUnbind(t.tail.Path(), name)
		t.tail, t.doc = nil, nil
		t.bound.Store(false)
		return nil, t.format, false
	}
	t.failed = false
	if reset {
		t.doc.Reset()
	}
	for _, l := range lines {
		t.doc.Apply(l)
	}
	return t.doc.Items(), t.format, true
}

// bind picks the session's transcript file among the candidates, or a newer
// one (Claude Code starts a new file on /clear and --resume): a candidate is
// taken when the screen shows one of its user prompts, or when it is the only
// candidate and no other session of the same harness in the same directory
// is unbound.
func (t *chatTap) bind(s *Server, e *entry, name string, scr []chat.Item) {
	now := time.Now()
	if t.roots == nil || now.Sub(t.rootsAt) >= chatRootsEvery {
		t.roots, t.rootsAt = harnessRoots(t.format, e.spec(), e.pid()), now
	}
	cands := chatCandidates(t.format, e.spec().Cwd, e.startedAt(), t.roots)
	screenKeys := chat.UserKeys(scr)
	var latest string
	if len(screenKeys) > 0 {
		latest = screenKeys[len(screenKeys)-1]
	}
	cur := ""
	stale := false
	if t.tail != nil {
		cur = t.tail.Path()
		docKeys := chat.UserKeys(t.doc.Items())
		if latest == "" || containsKey(docKeys, latest) {
			t.misses = 0
			return // still the right file
		}
		stale = !anyKey(docKeys, screenKeys)
	}
	var pick string
	var free []string
	for _, c := range cands {
		if c == cur || s.chatBoundElsewhere(c, name) {
			continue
		}
		if !t.rejected[c] {
			free = append(free, c)
		}
		keys := t.fileKeys(c)
		if latest != "" && containsKey(keys, latest) {
			pick = c
			break
		}
		if cur == "" && pick == "" && anyKey(keys, screenKeys) {
			pick = c
		}
	}
	if pick == "" && cur == "" && len(free) == 1 && !s.chatPeersUnbound(e, name, t.format) {
		pick = free[0]
	}
	if pick == "" {
		if !stale {
			t.misses = 0
			return
		}
		// The bound file holds none of the prompts on the screen: it is not
		// (or no longer) this session's transcript. Back to the screen.
		if t.misses++; t.misses >= chatStaleScans {
			s.chatUnbind(cur, name)
			if t.rejected == nil {
				t.rejected = map[string]bool{}
			}
			t.rejected[cur] = true
			t.tail, t.doc, t.misses = nil, nil, 0
			t.bound.Store(false)
			slog.Warn("chat: transcript does not match the screen, back to the screen", "session", name, "file", filepath.Base(cur))
		}
		return
	}
	if !s.chatBind(pick, name) {
		return
	}
	if cur != "" {
		s.chatUnbind(cur, name)
	}
	t.tail, t.doc = transcript.NewTail(pick), transcript.NewDoc(t.format)
	t.bound.Store(true)
	t.keys, t.misses = nil, 0
	slog.Info("chat: transcript bound", "session", name, "format", string(t.format), "file", filepath.Base(pick))
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if chat.SamePrompt(x, k) {
			return true
		}
	}
	return false
}

func anyKey(keys, want []string) bool {
	for _, k := range want {
		if containsKey(keys, k) {
			return true
		}
	}
	return false
}

// fileKeys decodes a candidate file (its tail window) and lists its user
// prompt keys, cached until the file's size changes.
func (t *chatTap) fileKeys(path string) []string {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if k, ok := t.keys[path]; ok && k.size == fi.Size() {
		return k.keys
	}
	tl, d := transcript.NewTail(path), transcript.NewDoc(t.format)
	lines, _, err := tl.Read()
	if err != nil {
		return nil
	}
	for _, l := range lines {
		d.Apply(l)
	}
	if t.keys == nil {
		t.keys = map[string]fileKeys{}
	}
	keys := chat.UserKeys(d.Items())
	t.keys[path] = fileKeys{size: fi.Size(), keys: keys}
	return keys
}

// harnessRoots lists the directories the harness keeps its transcripts in:
// <CLAUDE_CONFIG_DIR>/projects (Claude Code) or <CODEX_HOME>/sessions (Codex)
// as the session's processes see them. A wrapper (e.g. a profile switcher
// that runs "claude" with its own CLAUDE_CONFIG_DIR) sets the variable only
// in its child, so the environments of the session's process tree win over
// the session's spec; with none, the spec's value, else the default under
// HOME. Symlinks are resolved so one file has one path.
func harnessRoots(f transcript.Format, sp session.Spec, pid int) []string {
	var key, sub, def string
	switch f {
	case transcript.Claude:
		key, sub, def = "CLAUDE_CONFIG_DIR", "projects", ".claude"
	case transcript.Codex:
		key, sub, def = "CODEX_HOME", "sessions", ".codex"
	default:
		return nil
	}
	var roots []string
	add := func(dir string) {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			dir = r
		}
		for _, x := range roots {
			if x == dir {
				return
			}
		}
		roots = append(roots, dir)
	}
	if pid > 0 {
		for _, p := range descendants(pid, chatMaxProcs) {
			if d := procEnvValue(p, key); filepath.IsAbs(d) {
				add(filepath.Join(d, sub))
			}
		}
	}
	if len(roots) > 0 {
		return roots
	}
	env := envMap(sp)
	if d := env[key]; filepath.IsAbs(d) {
		add(filepath.Join(d, sub))
		return roots
	}
	home := env["HOME"]
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return []string{}
	}
	add(filepath.Join(home, def, sub))
	return roots
}

// chatCandidates lists the transcript files a session may have written,
// newest first: modified after the session started, in the harness's
// transcript roots for the session's working directory.
func chatCandidates(f transcript.Format, cwd string, started time.Time, roots []string) []string {
	if cwd == "" {
		return nil
	}
	since := started.Add(-2 * time.Second)
	var files []string
	for _, root := range roots {
		switch f {
		case transcript.Claude:
			files = append(files, recentFiles(filepath.Join(root, claudeProjectDir(cwd)), "*.jsonl", since)...)
		case transcript.Codex:
			for day := started.Add(-24 * time.Hour); !day.After(time.Now().Add(24 * time.Hour)); day = day.Add(24 * time.Hour) {
				dir := filepath.Join(root, day.Format("2006"), day.Format("01"), day.Format("02"))
				for _, p := range recentFiles(dir, "rollout-*.jsonl", since) {
					if codexCwd(p) == cwd {
						files = append(files, p)
					}
				}
			}
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return modTime(files[i]).After(modTime(files[j])) })
	return files
}

// claudeProjectDir is Claude Code's directory name for a working directory:
// every character that is not a letter or digit becomes "-".
func claudeProjectDir(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

func recentFiles(dir, pattern string, since time.Time) []string {
	m, _ := filepath.Glob(filepath.Join(dir, pattern))
	var out []string
	for _, p := range m {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && !fi.ModTime().Before(since) {
			out = append(out, p)
		}
	}
	return out
}

func modTime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// codexCwd reads the cwd of a rollout file's session_meta (its first line).
func codexCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	n, _ := f.Read(buf)
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(line), &meta) != nil || meta.Type != "session_meta" {
		return ""
	}
	return meta.Payload.Cwd
}

func envMap(sp session.Spec) map[string]string {
	m := map[string]string{}
	base := sp.BaseEnv
	if base == nil {
		base = os.Environ()
	}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	for k, v := range sp.Env {
		m[k] = v
	}
	return m
}

// chatBind records path as bound to session name; false if another session
// holds it.
func (s *Server) chatBind(path, name string) bool {
	if s.chatBoundElsewhere(path, name) {
		return false
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatBound == nil {
		s.chatBound = map[string]string{}
	}
	s.chatBound[path] = name
	return true
}

func (s *Server) chatUnbind(path, name string) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatBound[path] == name {
		delete(s.chatBound, path)
	}
}

// chatBoundElsewhere: path is bound to another session that still exists.
func (s *Server) chatBoundElsewhere(path, name string) bool {
	s.chatMu.Lock()
	other := s.chatBound[path]
	s.chatMu.Unlock()
	if other == "" || other == name {
		return false
	}
	if _, err := s.lookup(other); err != nil {
		s.chatUnbind(path, other)
		return false
	}
	return true
}

// chatPeersUnbound: another running session of the same harness in the same
// directory has no transcript bound yet (so a lone candidate is ambiguous).
func (s *Server) chatPeersUnbound(me *entry, name string, f transcript.Format) bool {
	cwd := me.spec().Cwd
	s.mu.Lock()
	var peers []*entry
	for n, e := range s.sessions {
		if n != name && e.state() == session.StateRunning {
			peers = append(peers, e)
		}
	}
	s.mu.Unlock()
	for _, e := range peers {
		if chatFormat(e) != f || e.spec().Cwd != cwd {
			continue
		}
		e.mu.Lock()
		tap := e.chat
		e.mu.Unlock()
		if tap == nil || !tap.bound.Load() {
			return true
		}
	}
	return false
}
