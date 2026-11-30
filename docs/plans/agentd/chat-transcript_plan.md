# Plan: chat items from the harness transcript (Claude Code, Codex) + better screen heuristics

Status: phases 1-5 implemented (2026-11-30); hook binding (`agentd transcript bind`) and the
`/proc/<pid>/fd` probe are deferred: the prompt-matching scan binds reliably in tests and on real
files. The tap is lazy (read on op chat, no goroutine) and there is no `chat.changed` event:
clients refetch with the view. Decided by José on 2026-11-30: reading the harness's own
transcript is accepted as a read-only, optional, preferred source for `claude` and `codex`
sessions; every other harness (and any session whose transcript cannot be found or read) keeps
the screen-derived chat with better heuristics.

## Problem

The chat mode builds entries from the screen: the view's transcript history (screen samples
aligned into lines) is grouped by `session.Items` (`internal/desktopui/app/session/chat.go`)
with text rules (`●`/`⏺` marks, bold tool name, indentation, `⎿`). During live updates a
sample taken mid-redraw, a lost indent, folded output (`+42 lines`) or a history gap break the
grouping: tool calls are not grouped and command output shows up as agent prose. Rules on
screen text cannot be made exact.

## Reference: Orca (stablyai/orca, MIT)

Orca never parses the screen for its chat. For agents running as TUIs in a PTY it reads the
transcript files the harness writes (Claude `~/.claude/projects/<encoded cwd>/<id>.jsonl`,
Codex `$CODEX_HOME/sessions/**/rollout-*.jsonl`), bound to the pane through the harness's
hooks (`session_id`, `transcript_path`) with a cwd/id lookup as fallback; it tails complete
lines from a byte offset (fs.watch 40 ms debounce + 1 s stat poll, rotation detected by
dev/ino/size/fingerprint), pairs `tool_use`/`tool_result` by id, and merges sources by
priority (transcript 3 > hook 2 > scrape 1), deduplicating by turn / normalised text.

## Design

### Sources and priority

Per session the daemon keeps one chat source:

- `transcript` (claude, codex profiles only): bound transcript file, decoded into typed items.
  Authoritative for everything it contains.
- `screen` (always): the existing view history, grouped by the shared item builder. For a
  transcript session it only supplies the live tail (text being streamed, a tool still running,
  output not yet written to the file).

Never a hard dependency: no file, unreadable file, unknown format, or a decoder error = the
session stays on `screen` (logged once, no secrets, no content).

### Shared item model (`internal/chat`, new package)

`chat.Item {id, kind: user|text|reasoning|tool|system, text, md?, tool?{call_id, name, title,
input, output, is_error?, done}, time?, live?}`. `chat.FromLines(lines, opts)` = today's
`session.Items` moved out of the desktop (desktop keeps a thin wrapper), so the daemon, the
desktop and (through the op) the mobile app share one grouping.

Heuristic improvements in `FromLines` (all harnesses):
1. While the session is `working`, lines after an open tool header that are not prose-marked
   (`●` + non-tool text) go to that tool's output, never to a new agent entry; the open tool
   is shown as `done: false` (live output card).
2. An unindented line right under tool output is output too while working; it becomes prose
   only once a mark line (`●`, `⏺`, `•`) or a user prompt starts a new entry.

### Transcript tap (`internal/transcript`, new package; no daemon import)

- `Tail`: byte offset, consumes only complete lines, detects replace/truncate (dev+ino, size
  shrink, 64-byte fingerprint before the offset), bounded initial read (last 2 MiB), lines
  over 8 MiB skipped.
- Decoders (tolerant: unknown record types and fields ignored, format drift = skip):
  - Claude: `type: user|assistant`, `message.content` string or blocks: `text`, `thinking`
    (reasoning), `tool_use {id, name, input}`, `tool_result {tool_use_id, content, is_error}`;
    user records holding only tool results attach to their call; `isMeta`, `isSidechain`
    (subagents) and command/system injections are skipped.
  - Codex rollout: `response_item` `message` (role user/assistant; developer skipped),
    `reasoning` (summary), `function_call`/`custom_tool_call`/`local_shell_call` +
    `*_output` by `call_id`; `event_msg` `user_message`/`agent_message` used only when the
    matching `response_item` is absent.
- Tool title: one line from the input (`command`, `file_path`, `pattern`, `url`, first string
  field), output capped (64 KiB per tool, tail kept).

### Binding a session to its transcript (daemon)

Tried in order, re-evaluated on a timer (2 s while unbound, 10 s once bound) and when a newer
candidate appears (Claude `/clear` and `--resume` start a new file):

1. Hook (exact, optional): `agentd transcript bind` reads a Claude Code `SessionStart` hook
   payload on stdin (`session_id`, `transcript_path`) and calls op `transcript_bind`; the
   daemon resolves the calling session by ancestry. `agentd hooks install --print` prints the
   snippet; never written automatically.
2. Open file: a `rollout-*.jsonl` / `*.jsonl` held open by the child or its descendants
   (`/proc/<pid>/fd`, Linux; Codex keeps its rollout open).
3. Candidate scan: Claude = files in `~/.claude/projects/<encoded cwd>/` (every
   non-alphanumeric rune of the cwd → `-`), Codex = `~/.codex/sessions/YYYY/MM/DD/` for the
   session's start date and the next day with `session_meta.cwd == cwd`; modified after the
   session started, not bound to another session. Exactly one candidate = bound; several =
   pick the one whose user prompts match the user prompts in the screen history; still
   ambiguous = stay on screen.

Paths come from the session's env (`HOME`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`), never outside
the user's home. Files are opened read-only, never written.

### Wire

Op `chat {name, after?, limit?}` → `{name, source: "transcript"|"screen", harness?, items[],
cursor, more, epoch, revision}`; view visibility rules (humans any session, a session itself
unless `agent_view`; relay devices any scope within their globs). Event `chat.changed {source,
revision}` (no content). `info.features` lists `chat`. Op `transcript_bind {session_id,
path}` (sessions only, the caller's own session; path must resolve under the expected dir).

Merge for transcript sessions: items from the transcript, then the screen tail = screen items
after the screen's last user prompt that matches the transcript's last user prompt, minus the
leading ones already present in the transcript (same kind + normalised text/title prefix);
those are returned with `live: true` and replaced as soon as the transcript has them.

### Clients

Desktop: uses op `chat` when the daemon lists the feature, else `chat.FromLines` on view lines
(same code). Mobile (agentd-app): same op through the relay; its agent implements rendering
and the heuristic fix for older daemons.

## Phases

1. Desktop heuristic fix (live tool output while working) in `session.Items` + tests. Brief
   agentd-app with the same rule.
2. `internal/chat`: move `Items` out of the desktop, keep behaviour, tests move along.
3. `internal/transcript`: tail + Claude/Codex decoders, fixtures from synthetic files (no real
   transcripts in the repo).
4. Daemon binding + tap per session + op `chat`, `transcript_bind`, event, feature; CLI
   `agentd chat NAME [--json]`, `agentd transcript bind`.
5. Desktop on op `chat`; brief agentd-app; docs (AGENTS.md contracts, README), release.
