package kit

import (
	"slices"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

// Scheme names (Settings.DarkScheme / LightScheme). They are the colour
// schemes of the mobile app (agentd-app theme.dart): the stored names match
// its enum names. "" and SchemeStandard are the mockups' palettes.
const (
	SchemeStandard  = "standard"
	SchemeMocha     = "mocha"
	SchemeAmoled    = "amoled"
	SchemeSolarized = "solarized"
	SchemeNord      = "nord"
	SchemeGruvbox   = "gruvbox"
	SchemeDracula   = "dracula"
	SchemeCream     = "cream"
	SchemeLatte     = "latte"
)

// Scheme names one colour scheme for the settings page.
type Scheme struct{ ID, Label string }

// DarkSchemes and LightSchemes list the schemes per brightness, in the
// order the UI offers them.
var (
	DarkSchemes = []Scheme{
		{SchemeStandard, "Predeterminado"}, {SchemeMocha, "Moka (Catppuccin)"}, {SchemeAmoled, "AMOLED negro"},
		{SchemeSolarized, "Solarizado oscuro"}, {SchemeNord, "Nord"}, {SchemeGruvbox, "Gruvbox"}, {SchemeDracula, "Dracula"},
	}
	LightSchemes = []Scheme{
		{SchemeStandard, "Predeterminado"}, {SchemeCream, "Crema"}, {SchemeLatte, "Latte (Catppuccin)"},
		{SchemeSolarized, "Solarizado claro"},
	}
)

// NormalizeScheme returns id when it is a scheme of that brightness, else
// SchemeStandard.
func NormalizeScheme(isDark bool, id string) string {
	list := LightSchemes
	if isDark {
		list = DarkSchemes
	}
	if slices.ContainsFunc(list, func(s Scheme) bool { return s.ID == id }) {
		return id
	}
	return SchemeStandard
}

// schemeColors are the few colours a scheme defines; the tinted backgrounds
// and borders of the states are mixed from them (AppPalette.scheme in the
// mobile app).
type schemeColors struct {
	bg, surface, raised, raised2, border, navBg, terminalBg string
	text, secondary, muted, faint                           string
	accent, waiting, working, success, danger               string
}

var schemeTable = map[bool]map[string]schemeColors{
	true: {
		SchemeMocha: {"#181825", "#1E1E2E", "#313244", "#45475A", "#3A3B50", "#11111B", "#11111B",
			"#CDD6F4", "#BAC2DE", "#A6ADC8", "#7F849C", "#B4BEFE", "#FAB387", "#89B4FA", "#A6E3A1", "#F38BA8"},
		SchemeAmoled: {"#000000", "#0B0B0C", "#17171A", "#212125", "#26262B", "#000000", "#000000",
			"#E8EAED", "#C8CCD1", "#9AA0A6", "#6B7075", "#9DB4FF", "#F0A04B", "#58A6FF", "#3FB950", "#FF9B9B"},
		SchemeSolarized: {"#002B36", "#073642", "#0D404D", "#154B59", "#1B4E5B", "#00252F", "#00212B",
			"#EEE8D5", "#BFC6C4", "#93A1A1", "#657B83", "#268BD2", "#CB4B16", "#2AA198", "#859900", "#DC322F"},
		SchemeNord: {"#2E3440", "#3B4252", "#434C5E", "#4C566A", "#4C566A", "#2A2F3A", "#242933",
			"#ECEFF4", "#D8DEE9", "#AEB6C4", "#7F899B", "#88C0D0", "#D08770", "#81A1C1", "#A3BE8C", "#BF616A"},
		SchemeGruvbox: {"#1D2021", "#282828", "#3C3836", "#504945", "#45403D", "#1D2021", "#1D2021",
			"#EBDBB2", "#D5C4A1", "#BDAE93", "#928374", "#83A598", "#FE8019", "#8EC07C", "#B8BB26", "#FB4934"},
		SchemeDracula: {"#21222C", "#282A36", "#343746", "#44475A", "#3E4152", "#1E1F29", "#191A21",
			"#F8F8F2", "#E2E2DC", "#B0B3C6", "#6272A4", "#BD93F9", "#FFB86C", "#8BE9FD", "#50FA7B", "#FF5555"},
	},
	false: {
		SchemeCream: {"#F4ECD8", "#FBF6E9", "#EFE5CD", "#E6DABE", "#DDD0B0", "#FBF6E9", "#2B2520",
			"#3B2F24", "#574738", "#6F604E", "#978670", "#9A5B2F", "#B45F06", "#2F6F8F", "#4F7A28", "#B23A2E"},
		SchemeLatte: {"#E6E9EF", "#EFF1F5", "#DCE0E8", "#CCD0DA", "#CCD0DA", "#EFF1F5", "#1E1E2E",
			"#363A4F", "#4C4F69", "#575A72", "#8C8FA1", "#1E66F5", "#FE640B", "#209FB5", "#40A02B", "#D20F39"},
		SchemeSolarized: {"#F3EDDA", "#FDF6E3", "#EEE8D5", "#E4DDC8", "#DAD3BD", "#FDF6E3", "#002B36",
			"#073642", "#3F555C", "#52666D", "#93A1A1", "#268BD2", "#CB4B16", "#2AA198", "#859900", "#DC322F"},
	},
}

// fromScheme builds the tokens of a scheme the way the mobile app's
// AppPalette.scheme does.
func fromScheme(isDark bool, sc schemeColors) *Tokens {
	h := ui.Hex
	surface, text := h(sc.surface), h(sc.text)
	accent, waiting, working, success, danger := h(sc.accent), h(sc.waiting), h(sc.working), h(sc.success), h(sc.danger)
	pick := func(d, l float32) float32 {
		if isDark {
			return d
		}
		return l
	}
	on := ui.Hex("#FFFFFF")
	scrim := ui.RGBA(24, 24, 27, 0.32)
	successText := success.Mix(ui.Hex("#000000"), 0.25)
	if isDark {
		on = h(sc.bg)
		scrim = ui.RGBA(0, 0, 0, 0.6)
		successText = success.Mix(text, 0.3)
	}
	return &Tokens{
		Dark: isDark,
		Bg:   h(sc.bg), Surface: surface, Raised: h(sc.raised), Raised2: h(sc.raised2), Border: h(sc.border),
		Divider: h(sc.raised), NavBg: h(sc.navBg), TerminalBg: h(sc.terminalBg),
		Text: text, Secondary: h(sc.secondary), Muted: h(sc.muted), Faint: h(sc.faint),
		Accent: accent, AccentBg: surface.Mix(accent, pick(0.16, 0.12)), AccentLight: accent.Mix(text, 0.35), OnAccent: on,
		Waiting: waiting, WaitingBg: surface.Mix(waiting, pick(0.14, 0.12)), WaitingBorder: surface.Mix(waiting, pick(0.24, 0.3)),
		QuestionBg: surface.Mix(waiting, pick(0.06, 0.05)), QuestionBorder: surface.Mix(waiting, 0.45), OnWaiting: on,
		Working: working, WorkingBg: surface.Mix(working, pick(0.15, 0.12)), OnWorking: on,
		Success: success, SuccessBg: surface.Mix(success, pick(0.14, 0.12)), SuccessText: successText,
		Danger: danger, DangerBg: surface.Mix(danger, pick(0.12, 0.1)), DangerBorder: surface.Mix(danger, 0.35),
		Scrim: scrim,
		Font:  FontUI, Mono: FontMono,
	}
}

// ResolveScheme returns the tokens of a scheme; an empty or unknown id gives
// the standard palette of that brightness.
func ResolveScheme(isDark bool, id string) *Tokens {
	if sc, ok := schemeTable[isDark][id]; ok {
		return fromScheme(isDark, sc)
	}
	if isDark {
		return dark()
	}
	return light()
}

// activeSchemes are the schemes Resolve and Apply use.
var activeSchemes atomic.Pointer[[2]string]

func init() { activeSchemes.Store(&[2]string{SchemeStandard, SchemeStandard}) }

// SetSchemes sets the dark and light schemes Resolve uses (unknown ids =
// standard). Apply calls it each frame.
func SetSchemes(darkID, lightID string) {
	activeSchemes.Store(&[2]string{NormalizeScheme(true, darkID), NormalizeScheme(false, lightID)})
}

func activeScheme(isDark bool) string {
	s := activeSchemes.Load()
	if isDark {
		return s[0]
	}
	return s[1]
}
