---
created_at: 2026-12-05T08:24:39.792013632Z
updated_at: 2026-12-05T14:09:33.948605302Z
tags:
    - plan
    - desktop
    - agentd
importance: 0.5
---
# Per-agent questions screen from the chat (plan)

Started 2026-12-05 (José). Continues [[dashboard_plan]], [[push-fcm_plan]] and [[team-desktop-ask-cards]]. Client only (desktop here, mobile in agentd-app by its agent). No daemon change.

## Problem
A push (or desktop notification) about an `agentd ask` question opens the agent's chat, but the question lives in the Panel ("Necesita tu atención"). The human has to go to the Panel to answer.

## Decisions (José, 2026-12-05)
- The chat header shows an icon with the number of open questions of that agent (hidden at 0).
- Clicking it opens a screen specific to that agent with only its pending questions, to answer there.
- The Panel does not change behaviour: it stays the central control view.
- (2026-12-05, second answer) The desktop notification of a new question opens the agent's questions screen instead of the Panel.

## Scope of "questions of an agent" (decided here)
1. Open mailbox questions the session asked (`board.sessions[].questions`).
2. Team cross asks raised by this session that wait for my decision as owner (`HostAsk.Role == owner`, state `pending_owner` or `pending_owner_pre`, `from` = `<me>/<session>` on that host).
Not included: terminal menus (the chat already shows them), blocked tasks, reviewer asks (other people's agents).

## Desktop (done 2026-12-05)
- `app/agentquestions.go`: `Live.AgentQuestionCount`, `Live.AgentBoardQuestions`, `IsAgentAsk`, `AgentQuestionsPath`.
- `app/panel/agentasks.go`: hidden area `agentasks`, route `/agents/preguntas/{host}/{session}` (sidebar parent Agentes), the Panel's question and ask cards; `Abrir chat`; back = the chat; empty state `Sin preguntas pendientes`.
- `app/session/session.go` `questionsButton`: icon `message-circle-question` (kit `IconQuestion`) + count, Waiting colours, label "N pregunta(s) pendiente(s)".
- `app/notify.go` `Notifier.sendAgent`: a new mailbox question (onBoards) and an owner team ask waiting for me (onTeams) open `AgentQuestionsPath(host, session)`; blocked tasks, reviewer asks, group and access requests keep their targets (Panel / Equipo).
- Verified: `go test -race ./internal/desktopui/...` (new `app/panel/agentasks_test.go`: button + navigation + answer + empty state, owner asks counted and reviewer asks not, hidden without questions, gone session; `TestNotifierBoards` / `TestNotifierTeamAsks` check the click targets), `go vet`, gofmt, `go list -deps ./cmd/agentd | grep -c mygo` = 0, screenshots of the chat header and the screen (fake backend).

## Mobile (agentd-app agent, brief #2898; done: app v1.20.0, commit 9babcc1)
Same contract: badge in the chat app bar, per-agent questions screen with the Panel's cards (owner cards extracted from Equipo > Pendientes into a shared widget), Panel unchanged; relay view-scope devices read only; a push of reason `question` keeps opening the chat.
