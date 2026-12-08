---
created_at: 2026-12-08T20:08:54.37631597Z
updated_at: 2026-12-08T20:08:54.37631597Z
tags:
    - plan
    - agentd
    - harness
    - grok
---
# Grok Build harness support — analysis and plan (2026-12-08)

Status: analysis done, nothing implemented. Builds on [[api-gateway-plan]] (ADR-A04: harness rules are profile data, never harness-specific Go paths) and the Program Status Protocol support (OSC 7501, see [[plans/herdr-compat_plan]]).

## Evidence (session grok@rsphp, grok 1.0.106, profile `default`)
Captured from `logs/grok@rsphp.log` (32 MB) replayed offline with `session.NewReplayer` + `screen.Split` + `screen.History` fed at DEC 2026 frame ends (probe kept outside the repo).

- Grok is a full-screen TUI: `?1049h` alt screen, DEC 2026 on every frame (155k frames), mouse 1000/1002/1003/1006, focus 1004, bracketed paste. Its own viewport scrolls inside the alt screen; nothing goes to scrollback.
- At startup it sends `OSC 7501 ; ? ST` (support probe) followed by `CSI > 0 q`. agentd never answers, so grok's `program_status = "auto"` stays off and no status is reported (only 6 queries in the log, 0 reports). Grok's docs: `auto` reports when the terminal answers the probe, or with Rex `REX_SESSION`/`REX_BLOCK` or Herdr 2 `HC_TERMINAL_ID`; `program_status = "on"` forces it. Grok reports working / blocked(permission|question|auth) / done / error / idle plus child records for subagents.
- **Prompt sending broken**: three `act prompt` from agentd-app today ended `busy`. Cause: profile `default` has no `prompt_marker`, so the input box row `│ ❯ │` gives `view.input.text = "❯"`; the guard "input line already holds text" refuses every prompt (force does not override). Delivery injection worked in November.
- **Transcript broken**: screen rows that change every frame are classified as transcript: header `dev /www/rsphp … 142k / 256k │ [Dashboard]`, the sticky current-turn prompt `❯ … 9:02 PM` + its continuation rows + the `▲` scroll mark, the spinner row `⠋ Responding… 18s … 2m9s ⇣133k [stop]`, the consent banner `Help improve Grok … [Opt out] [Opt in]` (4 rows), `▸ Watchers 1`. Frames never align with the stored tail, so History appends the whole viewport again after a `gap` on every sample: the view is the same answer repeated dozens of times.
- Chat (`chat.FromLines`): no user prompts recognised; each frame becomes one agent blob starting with `` `dev` `/www/rsphp` ``. Grok draws prose in a palette/foreground colour, so Markup wraps almost every run in backticks.
- Grok markers: user prompt `❯ ` (indented 5, right-aligned clock `8:56 PM`), tool group `◈ Explored 2 files, 2 searches, called 1 tool, ran 1 command`, `◆ Thought for 9.0s`, `◆ Subagent completed in 14s: …`, thinking block with left rule `┃`, turn end `Worked for 2m55s`. Title (OSC 0): `<spinner> - Waiting for response… - <session title> - grok`, states Thinking/Responding/Waiting/Compacting/Writing edit.
- Grok options that help: `grok --minimal` (inline mode, normal scrollback, collapsed blocks), `ui.timestamps = "off"`, opting out of the banner, `[ui.notifications] program_status = "on"`.

## Plan
### Phase 1 — answer the OSC 7501 support probe (generic, session)
`internal/session/snapshot.go` handler for 7501: payload `?` (optionally followed by `:`…) queues `ESC ] 7501 ; ? ST` to the reply queue (same path as emulator replies, honouring `SetReplyForwarding`: when a client is attached its terminal answers). Never echo report content. Advertise nothing else. Test with a fake child that sends the probe and reads the answer (`internal/session`, `-race`). Effect: grok (and any PSP program) reports status; view status follows `reported:*`, `blocked kind=permission|question` becomes `waiting`.
Workaround today, no code: `program_status = "on"` under `[ui.notifications]` in grok's config, then restart the grok session.

### Phase 2 — built-in `grok` profile (config only)
- `prompt_marker = "❯"`, `prompt_regex = (?m)^│?\s*❯( |$)` → fixes `busy input` (main prompt bug).
- `header_regex` for `dev <cwd> … NNNk / NNNk` and `info_regex` for banner / `▸ Watchers` rows; `busy_regex` `(Thinking|Responding|Compacting|Waiting for response|Writing \w+)…`; spinner chars braille; `menu_digit_action`, interrupt keys to confirm against the TUI (grok shows `Ctrl+c:cancel`).
- Harness lookup already knows `grok` (`KnownAgentCLIs`); `run --harness grok` should pick profile `grok`.

### Phase 3 — sticky header and trailing clock (needs a generic rule)
Header detection stops at the first non-matching row, so the sticky prompt's continuation rows and the `▲` row stay transcript. Options (pick one, generic):
a) profile key `header_end_regex` (`^▲$`): rows from the top through the first match are header when the first non-blank row matches `header_regex`.
b) recommend `--minimal` / inline mode for grok sessions and make it the profile's default command args.
Trailing clock `\s{2,}\d{1,2}:\d{2}( [AP]M)?$` on prompt/agent rows: profile key `strip_regex` applied in reflow, or `ui.timestamps = "off"`.

### Phase 4 — chat entries
Tool marks `◈`/`◆` as tool/reasoning headers (`chat` mark list is data-driven? today `● ⏺ •` are fixed: make marks a profile/LineOpts list), `Worked for …` as status note, thinking block `┃` as reasoning. Markup: grok's prose colour must not become `code` (profile key to ignore a default prose fg, or `code_ansi_colors=false` + treat the dominant fg of a line as plain).

### Phase 5 — fixtures
Record a short real grok capture (fixture `.log` + golden) in `internal/screen/testdata/grok-*.log` for Split/History/chat golden tests (no real CLI in automated tests: replay only).

Verification for every phase: gofmt, go vet, go test ./... (-race for session/daemon), plus a replay of the real log with the probe and a check of `agentd view grok@…` as human.
