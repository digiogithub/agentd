package proto

// ACP sessions (plan docs/plans/agentd/plans/acp-sessions_plan.md): an agent
// launched over the Agent Client Protocol (JSON-RPC on its stdio) instead of
// a PTY. It has no terminal: attach, type, dump with ansi/cells and act keys
// are refused; chat, view and act prompt/choose/interrupt/cancel work.

// FeatureACP is listed in InfoResult.Features by daemons that launch ACP
// sessions (RunArgs.Mode = RunModeACP).
const FeatureACP = "acp"

// Launch modes (RunArgs.Mode, SessionInfo.Mode).
const (
	// RunModeTerminal is the PTY session with screen reading (the default).
	RunModeTerminal = "terminal"
	// RunModeACP starts the profile's acp_cmd and speaks ACP with it.
	RunModeACP = "acp"
)

// ChatSourceACP is ChatResult.Source for an ACP session.
const ChatSourceACP = "acp"

// ACPInfo describes the ACP side of a session (SessionInfo.ACP).
type ACPInfo struct {
	// Agent is the agent's self-description from initialize (agentInfo).
	Agent *ACPAgent `json:"agent,omitempty"`
	// SessionID is the ACP session id (session/new, load or resume); empty
	// until the session is set up.
	SessionID string `json:"session_id,omitempty"`
	// Modes are the agent's session modes (session/new modes.availableModes)
	// and Mode the current one (current_mode_update).
	Modes []ACPMode `json:"modes,omitempty"`
	Mode  string    `json:"mode,omitempty"`
	// Commands are the agent's slash commands (available_commands_update).
	Commands []ACPCommand `json:"commands,omitempty"`
	// AdapterVersion is the version of the managed adapter (`agentd acp
	// install`) the session runs; empty when its command is not a managed
	// install.
	AdapterVersion string `json:"adapter_version,omitempty"`
}

// ACPAgent is an agent's name and version (initialize agentInfo).
type ACPAgent struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// ACPMode is one session mode an ACP agent offers.
type ACPMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ACPCommand is one slash command an ACP agent offers.
type ACPCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}
