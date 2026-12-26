package app

import (
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// NoAccount is the label of the Perfil group of sessions whose account is
// unknown.
const NoAccount = "Sin perfil"

// AccountOf returns the account (harness profile) an agentd session runs
// under, nil when the daemon does not know it.
func AccountOf(s backend.Session) *proto.SessionAccount {
	if s.Info == nil || s.Info.Account == nil || s.Info.Account.ID == "" {
		return nil
	}
	return s.Info.Account
}

// AccountName is the shown name of an account: its label, else its id.
func AccountName(a *proto.SessionAccount) string {
	if a == nil {
		return NoAccount
	}
	if a.Label != "" {
		return a.Label
	}
	return a.ID
}

// AccountColor is the account's colour (configured, else derived from the
// id: the same id has the same colour everywhere).
func AccountColor(a *proto.SessionAccount) ui.Color {
	if a == nil {
		return kit.Current().Muted
	}
	return kit.AccountColor(a.ID, a.Color)
}

// AccountTooltip explains an account chip: the name and how the daemon
// learned it.
func AccountTooltip(a *proto.SessionAccount) string {
	if a == nil {
		return ""
	}
	how := ""
	switch a.Source {
	case proto.AccountSourceLabel:
		how = "etiqueta de la sesión"
	case proto.AccountSourceEnv:
		how = "variable de entorno"
	case proto.AccountSourceDir:
		how = "directorio de configuración"
	case proto.AccountSourceArgv:
		how = "argumento del comando"
	}
	tip := "Perfil: " + AccountName(a)
	if a.Label != "" && a.Label != a.ID {
		tip += " (" + a.ID + ")"
	}
	if how != "" {
		tip += " · detectado por " + how
	}
	return tip
}

// AccountChip draws the account chip of a session (nothing when unknown).
func AccountChip(c *ui.Context, s backend.Session) {
	a := AccountOf(s)
	if a == nil {
		return
	}
	kit.AccountChip(c, AccountName(a), AccountColor(a)).Tooltip(AccountTooltip(a))
}
