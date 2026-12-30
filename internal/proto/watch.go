package proto

import "time"

// Watch subscriptions (plan docs/plans/agentd/plans/watch-subscriptions_plan.md):
// the agentd-watch service reads sources (commands, streams, agentd's own
// sessions) and puts a message in an agent's mailbox when a pattern matches,
// so agents do not spend tokens polling. The service connects to the daemon
// with op watch_link; agents and humans call op watch, which the daemon
// forwards with the identity it resolved.

// FeatureWatch (info.features): the daemon serves watch and watch_link.
const FeatureWatch = "watch"

// Watch ops.
const (
	OpWatch = "watch" // WatchArgs → WatchResult
	// OpWatchLink upgrades the connection of the agentd-watch service to the
	// symmetric link of internal/watchlink (humans on the socket only).
	OpWatchLink = "watch_link"
)

// EvWatchChanged is published (no session: humans only) when the service
// links or unlinks, or when a source, a proposal or a subscription changes
// (not at each event read). It carries no detail: call op watch.
const EvWatchChanged = "watch.changed"

// WatchChangedData is its data.
type WatchChangedData struct {
	Linked bool `json:"linked"`
}

// KindWatch is Message.Kind of a watch notice.
const KindWatch = "watch"

// Watch actions (WatchArgs.Action).
const (
	WatchStatus        = "status"
	WatchSources       = "sources"
	WatchSourceShow    = "source_show"
	WatchExts          = "exts"
	WatchSourceAdd     = "source_add"
	WatchSourceApprove = "source_approve" // humans
	WatchSourceReject  = "source_reject"  // humans
	WatchSourceRm      = "source_rm"
	WatchAdd           = "add"
	WatchLs            = "ls"
	WatchPause         = "pause"
	WatchResume        = "resume"
	WatchRenew         = "renew"
	WatchRm            = "rm"
	WatchTest          = "test"
)

// Emit modes of an exec source: what of the command's output is an event.
const (
	WatchEmitLines  = "lines"  // each line the previous run did not print
	WatchEmitJSONL  = "jsonl"  // each line is a JSON event {key,title,text,fields,link}
	WatchEmitChange = "change" // the whole output, when it changed
	WatchEmitExit   = "exit"   // the exit code, when it changed
	WatchEmitStatus = "status" // http: the response status, when it changed (start value 200)
	WatchEmitJSON   = "json"   // each new element of a JSON array (Items, Key)
)

// Source types (WatchSourceDef.Type).
const (
	WatchTypeExec       = "exec"       // Cmd, Script, Cwd, Stream, Emit, Items, Key
	WatchTypeHTTP       = "http"       // URL, Headers, Emit, Items, Key
	WatchTypePrometheus = "prometheus" // URL (server), Query, Headers: a series that appears or goes
	WatchTypeWebhook    = "webhook"    // Items, Format, Secret: the service receives POST /hook/<source>
	WatchTypeLua        = "lua"        // Script, Allow
	WatchTypeExt        = "ext"        // Ext, Options: Go code compiled into the service (package watchext)
)

// WatchFormatWhatsApp is the body Meta posts for a WhatsApp Business number.
const WatchFormatWhatsApp = "whatsapp"

// WatchSourceDef is what a source runs. Its hash is what a human approves.
type WatchSourceDef struct {
	Type       string   `json:"type"` // WatchType* | agentd (built in)
	Cmd        []string `json:"cmd,omitempty"`
	Script     string   `json:"script,omitempty"` // stored by the service, passed as the last cmd argument
	Cwd        string   `json:"cwd,omitempty"`
	EverySec   int      `json:"every_sec,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
	Stream     bool     `json:"stream,omitempty"` // the command keeps running; each line is an event
	Emit       string   `json:"emit,omitempty"`
	// Files are the SHA-256 of the files named in Cmd when it was approved:
	// a change stops the source until it is approved again.
	Files map[string]string `json:"files,omitempty"`

	URL string `json:"url,omitempty"`
	// Headers may refer to secrets the service reads at each request:
	// ${env:NAME} and ${file:PATH}.
	Headers map[string]string `json:"headers,omitempty"`
	Query   string            `json:"query,omitempty"` // PromQL
	Items   string            `json:"items,omitempty"` // dotted path of the array ("" = the document)
	Key     string            `json:"key,omitempty"`   // dotted field that identifies an item ("" = its whole content)
	// Allow is what a Lua script may reach: host:NAME[:PORT], run:ARGV PREFIX,
	// file:PATH, env:NAME.
	Allow []string `json:"allow,omitempty"`

	// Format of a webhook's body ("" = any JSON, or WatchFormatWhatsApp).
	// Secret, a reference like those of Headers, is the one the sender signs
	// with when it chooses it; without it the service makes one.
	Format string `json:"format,omitempty"`
	Secret string `json:"secret,omitempty"`

	Ext     string            `json:"ext,omitempty"`
	Options map[string]string `json:"options,omitempty"` // secret ones are ${env:NAME} or ${file:PATH}
}

// WatchExtInfo describes an extension of the running service.
type WatchExtInfo struct {
	Name    string           `json:"name"`
	Summary string           `json:"summary"`
	Options []WatchExtOption `json:"options,omitempty"`
}

// WatchExtOption is one of its settings.
type WatchExtOption struct {
	Name     string `json:"name"`
	Help     string `json:"help,omitempty"`
	Default  string `json:"default,omitempty"`
	Required bool   `json:"required,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
}

// WatchSourceInfo is a source as listed.
type WatchSourceInfo struct {
	Name       string         `json:"name"`
	State      string         `json:"state"` // approved | pending | rejected
	Update     bool           `json:"update_pending,omitempty"`
	ProposedBy string         `json:"proposed_by,omitempty"`
	Def        WatchSourceDef `json:"def"`
	Hash       string         `json:"hash"`
	Running    bool           `json:"running"`
	Down       bool           `json:"down,omitempty"`
	LastError  string         `json:"last_error,omitempty"`
	LastRun    time.Time      `json:"last_run,omitzero"`
	Events     uint64         `json:"events"` // read since the service started
	Subs       int            `json:"subs"`
	// A webhook source's address and secret (source_show; the secret for
	// humans only).
	HookURL   string `json:"hook_url,omitempty"`
	HookToken string `json:"hook_token,omitempty"`
	// Review (source_show) is the text a human reads before deciding: what
	// the source runs or reaches, in Spanish, with the whole script.
	Review string `json:"review,omitempty"`
	// QuestionID is the mailbox id of the open approval question.
	QuestionID int64 `json:"question_id,omitempty"`
}

// WatchSubInfo is a subscription as listed.
type WatchSubInfo struct {
	ID         string            `json:"id"`
	Session    string            `json:"session"`
	Source     string            `json:"source"`
	Match      string            `json:"match,omitempty"`
	Exclude    string            `json:"exclude,omitempty"`
	Where      map[string]string `json:"where,omitempty"`
	BatchSec   int               `json:"batch_sec"`
	MaxPerHour int               `json:"max_per_hour"`
	Once       bool              `json:"once,omitempty"`
	State      string            `json:"state"` // active | paused
	Reason     string            `json:"reason,omitempty"`
	ExpiresAt  time.Time         `json:"expires_at"`
	Matched    uint64            `json:"matched"`
	Unread     int               `json:"unread_events"` // not read by the agent yet
	Oldest     time.Time         `json:"oldest_unread,omitzero"`
}

// WatchArgs is the argument of op watch.
type WatchArgs struct {
	Action string `json:"action"`
	// Source names the source (source_*, add, test).
	Source string          `json:"source,omitempty"`
	Def    *WatchSourceDef `json:"def,omitempty"` // source_add
	// Hash (source_approve/reject): the proposal the human looked at; another
	// one is a conflict.
	Hash string `json:"hash,omitempty"`
	// ID names the subscription (pause, resume, renew, rm).
	ID string `json:"id,omitempty"`
	// Session is the subscriber: a session may only name itself (default).
	Session    string            `json:"session,omitempty"`
	Match      string            `json:"match,omitempty"`   // RE2, on "title text"
	Exclude    string            `json:"exclude,omitempty"` // RE2
	Where      map[string]string `json:"where,omitempty"`   // field → glob
	BatchSec   int               `json:"batch_sec,omitempty"`
	MaxPerHour int               `json:"max_per_hour,omitempty"`
	TTLSec     int64             `json:"ttl_sec,omitempty"`
	Once       bool              `json:"once,omitempty"`
}

// WatchResult is the answer; each action fills what it needs.
type WatchResult struct {
	Sources []WatchSourceInfo `json:"sources,omitempty"`
	Subs    []WatchSubInfo    `json:"subs,omitempty"`
	Exts    []WatchExtInfo    `json:"exts,omitempty"`
	Seen    int               `json:"seen,omitempty"`
	Matched int               `json:"matched,omitempty"`
	Samples []string          `json:"samples,omitempty"`
	Version string            `json:"version,omitempty"`
	Webhook string            `json:"webhook,omitempty"` // status: base URL of the webhook listener
	Note    string            `json:"note,omitempty"`
}

// ---- link (service ↔ daemon) ----

// Link methods. The daemon serves the first group, the service the second.
const (
	WatchLinkDeliver  = "deliver"  // WatchDeliver → WatchDelivered
	WatchLinkAsk      = "ask"      // WatchAsk → WatchDelivered
	WatchLinkStates   = "states"   // []int64 → map[int64]string (gone = "gone")
	WatchLinkSessions = "sessions" // nil → []WatchSession
	WatchLinkLaunch   = "launch"   // string → string (result text)
	WatchLinkClose    = "close"    // WatchClose → nil
	WatchLinkChanged  = "changed"  // nil → nil: publish watch.changed

	WatchLinkOp     = "op"     // WatchLinkOpArgs → WatchResult
	WatchLinkAnswer = "answer" // WatchAnswer → string (warning)
)

// WatchLinkOpArgs is op watch with the caller the daemon resolved.
type WatchLinkOpArgs struct {
	Caller  string    `json:"caller"`
	Session bool      `json:"session"`
	Args    WatchArgs `json:"args"`
}

// WatchDeliver stores one notice for a session. GID makes a retry return the
// message already stored. ReplaceID rewrites that message instead while it is
// still queued (Replaced false = it no longer is; nothing stored).
type WatchDeliver struct {
	To        string `json:"to"`
	Source    string `json:"source"`
	GID       string `json:"gid"`
	ReplaceID int64  `json:"replace_id,omitempty"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
}

// WatchDelivered is the stored message.
type WatchDelivered struct {
	ID       int64  `json:"id"`
	State    string `json:"state"`
	Replaced bool   `json:"replaced,omitempty"`
}

// WatchAsk is a question (or, without options, a message) to the human.
type WatchAsk struct {
	From    string   `json:"from"` // the session it is about; "" = the service
	GID     string   `json:"gid"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
	Options []string `json:"options,omitempty"`
}

// WatchAnswer is the human's reply to a WatchAsk.
type WatchAnswer struct {
	GID  string `json:"gid"`
	Body string `json:"body"`
}

// WatchClose answers an open question quietly.
type WatchClose struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

// WatchSession is what the agentd source sees of a session (no screen text).
type WatchSession struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Status   string `json:"status,omitempty"`
	Revision uint64 `json:"revision,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Blocked  int    `json:"blocked,omitempty"`
}
