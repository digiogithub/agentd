# Plan: in-place daemon upgrade (re-exec with handoff)

Status: in progress (2026-11-29). ROADMAP "Later": "Session persistence across daemon
restarts (re-exec with fd passing)". Goal: replace the daemon binary (and reload
`config.toml`) without killing running agent sessions, so that every release after the one
that ships this can be installed with `agentd daemon upgrade` instead of a restart.

## Why re-exec

Sessions live inside the daemon: it holds every PTY master and the agents are its children.
`exec(2)` keeps the pid, the children, and every file descriptor without `FD_CLOEXEC`. So the
daemon can hand its PTY masters, its listening socket and its lock to the new binary in the
same process: systemd sees the same MainPID (no unit restart, `KillMode` never fires), the
agents see nothing. Rejected: per-session holder processes (large refactor of the session
contract, `KillMode` change; maybe later for crash safety) and systemd's fd store (needs
`KillMode=mixed`, children no longer ours, systemd only).

Limit: a crash of the daemon still kills the sessions (unchanged).

## Flow

Old daemon, op `upgrade {binary?}` (humans on the socket only; never sessions or relay
devices; CLI `agentd daemon upgrade [--binary PATH]`, systemd `ExecReload`):

1. Binary: `binary` or the path the daemon was started from (resolved at start, because
   `/proc/self/exe` points to a deleted inode once a package replaced the file).
2. Preflight: run `<binary> daemon handoff-version`; it must print a handoff format this
   daemon writes (`HandoffVersion`). Otherwise `invalid`, nothing changes.
3. Keep a copy of the running binary (`$STATE/daemon-prev`, 0700) for the fallback.
4. Quiesce: mark upgrading (new ops `not_ready`), stop accepting (listener kept open), take
   every session's inject lock (10 s, else abort and resume: `busy`), stop delivery,
   retention, hc listener, notify, push, relay; the bus says `bye`; close client connections
   (attaches and subscribers reconnect; the epoch changes, so clients resync as today).
5. Per running session: stop the reader with a read deadline (unread bytes stay in the
   kernel's PTY buffer), flush the held sync frame, then snapshot: spec (env includes
   `AGENTD_TOKEN`), pid, start time, size, base size, profile name, labels, tasks, turn
   records, attention, DEC modes, title, cwd, counters, input timestamps, draft, program
   statuses, screen paint (scrollback lines + redraw). Exited sessions: same, no fd.
6. Close mailbox/backlog stores. Write the handoff JSON to an unlinked 0600 file in the state
   dir (never visible on disk), clear `FD_CLOEXEC` on it, the PTY masters, the listener and
   the lock, set `AGENTD_HANDOFF_FD`, `exec(binary, [binary daemon ...])`.
7. exec failed: exec the kept copy with the same handoff; that failing too: resume in place
   (restart readers and loops) and answer the error.

New daemon (`daemon.Main` sees `AGENTD_HANDOFF_FD`): reads and closes the handoff, unsets the
variable (children must not inherit it), adopts listener + lock instead of `Listen`, reloads
config, reopens the stores, restores every session (`session.Adopt`: new emulator painted from
the snapshot with replies off, modes/counters restored, `os.FindProcess(pid).Wait()` instead of
`exec.Cmd.Wait`), starts view watchers and exit watchers, then `Serve`. A handoff it cannot
parse: exec `daemon-prev` with the same fd (phase 3). A session it cannot adopt: logged,
its fd closed (that agent gets SIGHUP), the others continue.

Lost on upgrade (documented): attach/subscribe connections, event replay ring and view
revisions (new epoch), pending relay invites, notify/push debounce state, delivery cooldowns,
scrollback beyond what the emulator kept, the scroll region / SGR pen / charsets that Redraw
does not restore.

## Phases

1. `session.Adopt` + `Session.Detach` (stop reader, snapshot) + state type; tests with `sh`
   and the fake TUI: detach, adopt on the same fd in-process, the child keeps running, input
   and output work, exit is observed.
2. Daemon handoff: `Server.PrepareHandoff` / `Server.Restore`, listener + lock adoption,
   op `upgrade`, `daemon.Main` handoff path; in-process test (two servers, same fds) and an
   end-to-end test in `cmd/agentd` (built binary, real exec, `sh` session survives, token and
   delivery still work).
3. Fallback to `daemon-prev`, preflight `handoff-version`.
4. CLI `agentd daemon upgrade`, `ExecReload` in `packaging/agentd.service`, AGENTS.md,
   README, `docs/release.md`, ROADMAP.

The first release with this still needs one restart to get onto it (older daemons cannot hand
off).
