package app

import (
	"net/url"
	"strings"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// Questions of one agent (plan docs/plans/agentd/plans/agent-asks-screen_plan.md):
// the chat header shows how many decisions the agent waits for and opens a
// screen with only those, so a notification that lands on the chat can be
// answered there. The Panel keeps listing every one of them.

// AgentQuestionsBase is the route prefix of the questions screen of an agent.
const AgentQuestionsBase = "/agents/preguntas"

// AgentQuestionsPath is the questions screen of one agent.
func AgentQuestionsPath(hostID, name string) string {
	return AgentQuestionsBase + "/" + url.PathEscape(hostID) + "/" + url.PathEscape(name)
}

// AgentBoardQuestions returns the open mailbox questions that session name
// of hostID asked (its board entry), oldest first.
func (l *Live) AgentBoardQuestions(hostID, name string) []proto.BoardQuestion {
	for _, hb := range l.Boards {
		if hb.HostID != hostID {
			continue
		}
		for _, s := range hb.Board.Sessions {
			if s.Name == name {
				return s.Questions
			}
		}
	}
	return nil
}

// IsAgentAsk reports whether a team ask was raised by session name of the
// ask's host and waits for my decision as that agent's owner (pre-approval or
// confirmation). Reviewer asks come from other people's agents.
func IsAgentAsk(a backend.HostAsk, name string) bool {
	if a.Role != backend.AskRoleOwner || !a.WaitingForMe() {
		return false
	}
	_, sess, ok := strings.Cut(a.From, "/")
	return ok && sess == name
}

// AgentQuestionCount is the number the chat header shows: open mailbox
// questions of the agent plus its team asks waiting for my decision.
func (l *Live) AgentQuestionCount(hostID, name string) int {
	n := len(l.AgentBoardQuestions(hostID, name))
	seen := map[string]bool{}
	for _, ht := range l.TeamsOf(hostID) {
		for _, a := range ht.Asks {
			key := ht.Status.Team + "/" + a.Ask
			if IsAgentAsk(a, name) && !seen[key] {
				seen[key] = true
				n++
			}
		}
	}
	return n
}
