# Fix: chat view frozen on another session's transcript (wrapper CLAUDE_CONFIG_DIR)

Date: 2026-12-22. Builds on [[chat-transcript_plan]] and [[agentd/plans/chat-transcript_plan.md]].

## Symptom
`claude@symposium` (started as `cma claude --profile trabajo -- ...`) showed stale text in the
desktop/mobile Chat view while the Terminal view was current.

## Cause
The transcript lookup used `CLAUDE_CONFIG_DIR` from the session's spec env. `cma` sets it only in the
claude process it starts, so the daemon searched `~/.claude/projects/<cwd>/` and found a file of
another session in the same directory (default account, `claude@symposium2`). It was the only
candidate, and every other claude session in that cwd was bound, so the lone-candidate rule bound it
(journal: `chat: transcript bound session=claude@symposium file=19b63d7a-...`). While bound, a file is
replaced only by a candidate that holds the screen's latest prompt. The right file was never a
candidate, so the chat stayed on the stale file.

## Change
- `internal/daemon/chat.go`: `harnessRoots(format, spec, pid)` takes `CLAUDE_CONFIG_DIR`/`CODEX_HOME`
  from `/proc/<pid>/environ` of the session child and its descendants (up to 64). It falls back to
  the spec env, then to the default under HOME, and resolves symlinks. The roots are cached per tap
  and refreshed every minute. `chatCandidates(format, cwd, started, roots)` scans every root.
- Stale binding: if the bound file holds none of the screen's prompts for `chatStaleScans` (3) bound
  scans in a row, it is unbound, back to the screen (WARN `chat: transcript does not match the
  screen`). The file is recorded in `rejected`, so the lone-candidate rule never takes it again;
  a prompt match still can.
- `chatScanBound` is now a variable, with `SetChatScanBoundForTest` in `export_test.go`.
- `procenv_linux.go`: `procEnvValue`, `descendants`; `procenv_other.go`: stubs.
- AGENTS.md "Chat entries" documents both rules.

## Verified
- `TestChatTranscriptUnderWrapperConfigDir`: a decoy file under HOME and the real one under the
  wrapper's dir. The chat binds the real one.
- `TestChatDropsTranscriptThatMatchesNoPrompt`: a wrong file is bound, dropped, and not rebound.
- `go vet ./...` is clean. `go test ./...` passes, except `TestActAmbientAttachInputIsNotHuman`, which
  timed out once under load and passes when rerun (with and without the patch).
- `go test -race -run TestChat` passes.

## Notes
- Messages logged with `slog.Info` go to the journal (stderr), not to `daemon.log`. Diagnose binding
  with `journalctl --user -u agentd | grep chat:`.
