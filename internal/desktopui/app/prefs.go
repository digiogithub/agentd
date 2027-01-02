package app

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/kit"
)

// Settings are the local preferences of the desktop app (Ajustes). They
// live in $XDG_CONFIG_HOME/agentd/desktop/settings.json (0600).
type Settings struct {
	NotifyWaiting  bool `json:"notify_waiting"`
	NotifyTurnDone bool `json:"notify_turn_done"`
	NotifyExit     bool `json:"notify_exit"`
	// NotifyQuestion: an agent asks the human (a mailbox question);
	// NotifyBlocked: an agent marks a task blocked. Both default on.
	NotifyQuestion bool `json:"notify_question"`
	NotifyBlocked  bool `json:"notify_blocked"`
	// NotifyTeamPending: a person or a device asks to join a team where
	// this user is an admin (default on).
	NotifyTeamPending bool     `json:"notify_team_pending"`
	ReplyFromAlert    bool     `json:"reply_from_notification"`
	Theme             kit.Mode `json:"theme"`
	// DarkScheme / LightScheme are the colour schemes used when the
	// appearance is dark or light (kit.DarkSchemes / kit.LightSchemes ids,
	// "" = standard; same schemes as the mobile app).
	DarkScheme  string `json:"dark_scheme,omitempty"`
	LightScheme string `json:"light_scheme,omitempty"`
	// QuestionsPinned keeps the Preguntas window on top of other windows and
	// lets it pop up in the screen corner when a question arrives (default
	// true; unpinning it closes the window).
	QuestionsPinned bool `json:"questions_pinned"`
	// OrbX / OrbY is where the user dragged the questions orb (OrbMoved
	// false = the bottom-right corner).
	OrbMoved bool `json:"orb_moved,omitempty"`
	OrbX     int  `json:"orb_x,omitempty"`
	OrbY     int  `json:"orb_y,omitempty"`
	// TopBar shows the top bar (a notch-like window hanging from the top
	// edge of the primary display with what waits for the user; it replaces
	// the orb). Default off.
	TopBar bool `json:"top_bar,omitempty"`
	// TopBarX is where the user dragged the top bar: its centre as a
	// fraction of the work area's width (0 = the centre).
	TopBarX float64 `json:"top_bar_x,omitempty"`
	Muted   []Mute  `json:"muted,omitempty"`
	// AgentsGroup is how the agents list groups sessions: GroupProject
	// (default), GroupState or GroupAccount.
	AgentsGroup string `json:"agents_group,omitempty"`
	// PanelView is the Panel's view: PanelByAgent ("" = default),
	// PanelBoard or PanelTeam.
	PanelView string `json:"panel_view,omitempty"`
	// TeamBoardViews is the board view the Panel's Equipo view shows per
	// team (key host/team): "" or missing = my groups, TeamViewAll = the
	// whole team (admins), "group:<name>" = one of my groups.
	TeamBoardViews map[string]string `json:"team_board_views,omitempty"`
	// ChatFontSize is the size of the chat view's prose in points (0 = the
	// default, DefaultChatFontSize; kept within MinChatFontSize..MaxChatFontSize).
	ChatFontSize float32 `json:"chat_font_size,omitempty"`
	// ChatFont is the chat prose font: ChatFontSans ("" = default),
	// ChatFontSerif, ChatFontMono, ChatFontLegible or ChatFontReading.
	ChatFont string `json:"chat_font,omitempty"`
	// ChatLineHeight is the line spacing of the chat prose: ChatLineCompact,
	// ChatLineNormal ("" = default) or ChatLineWide.
	ChatLineHeight string `json:"chat_line_height,omitempty"`
	// ChatHideTools makes every chat start with tool calls, reasoning and
	// status notes hidden (only prompts, agent prose and code blocks shown);
	// false = shown, the default. Each session view can override it from its
	// "Más acciones" menu without changing this.
	ChatHideTools bool `json:"chat_hide_tools,omitempty"`
	// LaunchMode is how Nueva sesión launches agentd agents by default:
	// LaunchTerminal ("" = default: a PTY read from the screen) or LaunchACP
	// (Agent Client Protocol, chat only). The form falls back to terminal
	// where ACP is unavailable.
	LaunchMode string `json:"launch_mode,omitempty"`
}

// Values of Settings.LaunchMode (the same words as proto.RunModeTerminal and
// proto.RunModeACP).
const (
	LaunchTerminal = "terminal"
	LaunchACP      = "acp"
)

// LaunchModeOrDefault is LaunchMode, LaunchTerminal when unset or unknown.
func (s Settings) LaunchModeOrDefault() string {
	if s.LaunchMode == LaunchACP {
		return LaunchACP
	}
	return LaunchTerminal
}

// TeamViewAll is the TeamBoardViews value of the whole-team board (team
// admins; board scope "team").
const TeamViewAll = "team"

// TeamViewGroup is the TeamBoardViews value of one group's board.
func TeamViewGroup(name string) string { return "group:" + name }

// TeamViewParts splits a TeamBoardViews value into the board scope and group
// to ask for ("" "" = the default view: my groups).
func TeamViewParts(v string) (scope, group string) {
	if v == TeamViewAll {
		return "team", ""
	}
	if g, ok := strings.CutPrefix(v, "group:"); ok && g != "" {
		return "groups", g
	}
	return "", ""
}

// Chat font defaults and limits.
const (
	DefaultChatFontSize float32 = 14.5
	MinChatFontSize     float32 = 11
	MaxChatFontSize     float32 = 24
)

// Values of Settings.ChatFont.
const (
	ChatFontSans  = "sans"
	ChatFontSerif = "serif"
	ChatFontMono  = "mono"
	// ChatFontLegible is Atkinson Hyperlegible Next, ChatFontReading
	// Literata (both embedded, kit.FontLegible / kit.FontReading).
	ChatFontLegible = "legible"
	ChatFontReading = "reading"
)

// ChatFonts lists the chat fonts in the order the UI offers them.
var ChatFonts = []string{ChatFontSans, ChatFontSerif, ChatFontMono, ChatFontLegible, ChatFontReading}

// ChatFontLabels name the chat fonts (ChatFonts order) in the UI.
var ChatFontLabels = []string{"Sans", "Serif", "Monoespaciada", "Legible (Atkinson Hyperlegible)", "Lectura (Literata)"}

// Values of Settings.ChatLineHeight.
const (
	ChatLineCompact = "compact"
	ChatLineNormal  = "normal"
	ChatLineWide    = "wide"
)

// ChatLineHeights lists the line spacings in the order the UI offers them.
var ChatLineHeights = []string{ChatLineCompact, ChatLineNormal, ChatLineWide}

// ChatLineLabels name the line spacings (ChatLineHeights order) in the UI.
var ChatLineLabels = []string{"Compacto", "Normal", "Amplio"}

// Line heights of the chat prose at ChatLineNormal: agent text (Markdown)
// and the user's own messages.
const (
	ChatAgentLineHeight float32 = 1.5
	ChatUserLineHeight  float32 = 1.45
)

// ChatSize is ChatFontSize with the default applied and clamped.
func (s Settings) ChatSize() float32 {
	if s.ChatFontSize == 0 {
		return DefaultChatFontSize
	}
	return min(max(s.ChatFontSize, MinChatFontSize), MaxChatFontSize)
}

// ChatFontOrDefault is ChatFont with the default applied ("" or unknown = sans).
func (s Settings) ChatFontOrDefault() string {
	if slices.Contains(ChatFonts, s.ChatFont) {
		return s.ChatFont
	}
	return ChatFontSans
}

// ChatLineHeightOrDefault is ChatLineHeight with the default applied ("" or
// unknown = normal).
func (s Settings) ChatLineHeightOrDefault() string {
	if slices.Contains(ChatLineHeights, s.ChatLineHeight) {
		return s.ChatLineHeight
	}
	return ChatLineNormal
}

// ChatLineScale is the factor ChatLineHeight applies to the chat prose's
// line heights and paragraph gaps: 0.87 compact (agent lines 1.5 -> 1.3),
// 1 normal, 1.2 wide (1.5 -> 1.8).
func (s Settings) ChatLineScale() float32 {
	switch s.ChatLineHeightOrDefault() {
	case ChatLineCompact:
		return 0.87
	case ChatLineWide:
		return 1.2
	}
	return 1
}

// Values of Settings.AgentsGroup.
const (
	GroupProject = "project"
	GroupState   = "state"
	GroupAccount = "account" // host + session account (harness profile)
)

// Values of Settings.PanelView.
const (
	PanelByAgent = "agent"
	PanelBoard   = "board"
	PanelTeam    = "team"
)

// Mute silences the notifications of one session until a time.
type Mute struct {
	Session string    `json:"session"` // Session.Key()
	Label   string    `json:"label"`   // shown name
	Until   time.Time `json:"until"`
}

// DefaultSettings match the mockup: waiting, turn done, questions, blocked
// tasks and reply on.
var DefaultSettings = Settings{NotifyWaiting: true, NotifyTurnDone: true, NotifyExit: false, NotifyQuestion: true, NotifyBlocked: true,
	NotifyTeamPending: true, ReplyFromAlert: true, QuestionsPinned: true, Theme: kit.ModeDark, AgentsGroup: GroupProject, PanelView: PanelByAgent}

// Prefs stores Settings, in a file or in memory.
type Prefs struct {
	mu   sync.Mutex
	path string
	s    Settings
}

// DefaultPrefsPath is where the settings file lives.
func DefaultPrefsPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "agentd", "desktop", "settings.json")
}

// NewPrefs loads path ("" keeps the settings in memory). A missing or broken
// file gives the defaults.
func NewPrefs(path string) *Prefs {
	p := &Prefs{path: path, s: DefaultSettings}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			s := DefaultSettings
			if json.Unmarshal(b, &s) == nil {
				p.s = s
			}
		}
	}
	return p
}

// Get returns a copy of the settings.
func (p *Prefs) Get() Settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.s
	s.Muted = slices.Clone(p.s.Muted)
	s.TeamBoardViews = maps.Clone(p.s.TeamBoardViews)
	return s
}

// Update changes the settings and saves them.
func (p *Prefs) Update(fn func(s *Settings)) error {
	p.mu.Lock()
	fn(&p.s)
	s := p.s
	path := p.path
	p.mu.Unlock()
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// IsMuted reports whether key is muted at now.
func (s Settings) IsMuted(key string, now time.Time) bool {
	for _, m := range s.Muted {
		if m.Session == key && now.Before(m.Until) {
			return true
		}
	}
	return false
}

// ChatFamily is the font family of a Settings.ChatFont value.
func ChatFamily(font string) string {
	switch font {
	case ChatFontSerif:
		return "serif"
	case ChatFontMono:
		return kit.MonoFamily()
	case ChatFontLegible:
		return kit.FontLegible + ", sans-serif"
	case ChatFontReading:
		return kit.FontReading + ", serif"
	}
	return kit.FontUI + ", sans-serif"
}
