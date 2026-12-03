---
created_at: 2026-12-02T22:13:02.233899457Z
updated_at: 2026-12-03T00:46:50.681319692Z
importance: 0.5
---
Mirror of the repo file docs/plans/agentd/team-channels_plan.md (read that file for the phase table).

Status 2026-12-03: all stories of epic AGED-EP-0008 implemented and verified: F0-F6 (0052-0063) by subagents coordinated from claude@agentd, mobile M1-M3 (0064-0066) by claude@agentd-app, live-tested against snapshot 4 (relay + hub + two daemons + app Dart code). Full `go test -race ./...` green except two pre-existing failures that also fail on clean HEAD (TestChatFromClaudeTranscript, TestPurgeOlderThanUsesDaemonClock). Nothing committed: ~138 changed/new paths waiting for José's commit decision (agentd ask #2527); desktop device key in the OS keychain waits for #2528.

Feature notes: [[agentd/features/team-core]], [[agentd/features/team-config-state]], [[agentd/features/team-hub-server]], [[agentd/features/team-daemon-link]], [[agentd/features/team-mailbox-v5]], [[agentd/features/team-channels-messaging]], [[agentd/features/team-cross-ask]], [[agentd/features/team-desktop-admin]], [[agentd/features/team-desktop-ask-cards]], [[agentd/features/team-board]], [[agentd/features/team-desktop-board]], [[agentd/features/team-leases]], [[agentd/features/team-hardening-docs]]. Design [[design/team-channels]], analysis [[agentd/design/team-channels-analysis]].
