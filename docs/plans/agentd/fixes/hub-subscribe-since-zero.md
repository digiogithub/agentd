---
created_at: 2026-12-30T12:38:48.089707178Z
updated_at: 2026-12-30T12:38:48.089707178Z
tags:
    - fix
    - team
    - tests
---
# Hub: events between hello and subscribe on a fresh hub were lost

Found while releasing [[agentd/features/watch-more-sources.md]]; part of [[agentd/plans/team-channels_plan.md]].

**What changed.** `internal/hub/events.go` `bus.subscribe` replays whenever an epoch is given, also with `since_seq` 0. Before, 0 meant
"no replay", but `hello` answers 0 on a hub that has not published anything yet: a roster accepted between a member's `hello` and its
`subscribe` was lost and the member stayed `pending` until the next event or reconnection.

**Tests made reliable on slow machines.** `fakeHub` in `internal/daemon/team_test.go` replays like the hub;
`TestActAmbientAttachInputIsNotHuman` and `TestAttachFocusReportsOnlyWhenRequested` wait for the attach queues;
`TestCancelThenResume` (`internal/acpbridge`) waits longer for the interrupted fake to exit. The product still waits 1 s there: a
prompt sent right after a cancel fails when claude needs longer than that to exit (prototype bridge, known limit).

**Verified.** `TestSubscribeSinceZeroReplays`; the team test failed 11 of 24 runs on one CPU before and 0 of 40 after; full suites of
`internal/hub`, `internal/daemon` and `internal/acpbridge` with `-race`, the last two with limited CPU.
