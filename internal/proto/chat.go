package proto

// Op chat: a session's conversation as chat entries (plan
// docs/plans/agentd/chat-transcript_plan.md). For claude and codex sessions
// the daemon reads the harness's own transcript file when it can find it
// (source "transcript"), with what the screen shows beyond it appended as
// live entries; otherwise the entries are built from the view's transcript
// lines (source "screen"). Same visibility rules as op view.

const OpChat = "chat" // ChatArgs → ChatResult

// FeatureChat is listed in InfoResult.Features by daemons that serve op chat.
const FeatureChat = "chat"

// Chat sources.
const (
	ChatSourceTranscript = "transcript"
	ChatSourceScreen     = "screen"
)

// MaxChatItems is the most entries op chat returns.
const MaxChatItems = 2000

// ChatArgs: Limit = newest entries (0 = 500, at most MaxChatItems).
//
// SinceDigest: a digest from an earlier answer; when the answer would be the
// same the daemon returns {not_modified, digest} only.
//
// After: the id of an entry the client already has that was neither running
// nor live. The answer then holds only the entries after it (Partial); the
// client keeps its entries up to and including After and replaces the rest.
// An id the daemon no longer has (file replaced, trimmed) gives the full list.
//
// OutputMax caps the bytes of each tool entry's text (its tail is kept) and
// call (its head); a capped entry has Truncated. 0 = no cap.
//
// ID asks for one entry in full (no cap): items = [that entry], not_found
// when gone. Screen entries have no id.
type ChatArgs struct {
	Name        string `json:"name"`
	Limit       int    `json:"limit,omitempty"`
	SinceDigest string `json:"since_digest,omitempty"`
	After       string `json:"after,omitempty"`
	OutputMax   int    `json:"output_max,omitempty"`
	ID          string `json:"id,omitempty"`
}

// ChatResult: Format is the transcript format ("claude", "codex") when the
// source is the transcript. Status and Revision are the view's at the time.
type ChatResult struct {
	Name     string     `json:"name"`
	Source   string     `json:"source"`
	Format   string     `json:"format,omitempty"`
	Status   string     `json:"status"`
	Epoch    string     `json:"epoch"`
	Revision uint64     `json:"revision"`
	Items    []ChatItem `json:"items"`
	More     bool       `json:"more,omitempty"`
	// Digest identifies this answer (for since_digest).
	Digest      string `json:"digest,omitempty"`
	NotModified bool   `json:"not_modified,omitempty"`
	// Partial: items are the entries after args.after only.
	Partial bool `json:"partial,omitempty"`
}

// ChatKind is the role of a chat entry.
type ChatKind string

// Chat entry kinds.
const (
	ChatUser      ChatKind = "user"
	ChatAgent     ChatKind = "agent"
	ChatReasoning ChatKind = "reasoning"
	ChatTool      ChatKind = "tool"
	ChatSystem    ChatKind = "system"
)

// ChatItem is one chat entry.
type ChatItem struct {
	// ID is stable for transcript entries (record id, tool call id); screen
	// entries have none.
	ID    string   `json:"id,omitempty"`
	Kind  ChatKind `json:"kind"`
	Title string   `json:"title,omitempty"` // tool: the call, its first line ("Bash(go test ./...)")
	Call  string   `json:"call,omitempty"`  // tool: the whole call when it spans several lines
	Meta  string   `json:"meta,omitempty"`  // tool: "4,1 s", "+42 −7"
	// Text: agent prose (CommonMark), the prompt, reasoning, or the tool's output.
	Text string `json:"text,omitempty"`
	OK   *bool  `json:"ok,omitempty"` // tool outcome when known
	// Tool is the tool name when the source tells it (transcript entries).
	Tool string `json:"tool,omitempty"`
	// Running: a tool call whose result has not arrived yet.
	Running bool `json:"running,omitempty"`
	// Live: taken from the screen while the transcript has not caught up.
	Live bool   `json:"live,omitempty"`
	Time string `json:"time,omitempty"` // transcript entries: RFC 3339
	// Truncated: text or call was capped by args.output_max.
	Truncated bool `json:"truncated,omitempty"`
}
