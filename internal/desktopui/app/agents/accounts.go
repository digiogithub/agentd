package agents

import (
	"sort"
	"strings"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// Session accounts in the agents list (AGED-US-0088): a stripe in the
// account colour on each card, a chip with its name, the Perfil grouping
// and the account filter chips.

// accountCount is one account of the listed sessions.
type accountCount struct {
	acc *proto.SessionAccount // the first session's (label and colour)
	n   int
}

// listAccounts returns the accounts of the sessions matching the search,
// sorted by name (the account filter is not applied: its chips list every
// account).
func listAccounts(sessions []backend.Session, q string) []accountCount {
	byID := map[string]int{}
	var out []accountCount
	for _, s := range sessions {
		if q != "" && !strings.Contains(strings.ToLower(app.SessionTitle(s)), q) {
			continue
		}
		acc := app.AccountOf(s)
		if acc == nil {
			continue
		}
		if i, ok := byID[acc.ID]; ok {
			out[i].n++
			continue
		}
		byID[acc.ID] = len(out)
		out = append(out, accountCount{acc: acc, n: 1})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(app.AccountName(out[i].acc)), strings.ToLower(app.AccountName(out[j].acc))
		if a != b {
			return a < b
		}
		return out[i].acc.ID < out[j].acc.ID
	})
	return out
}

func hasAccount(accs []accountCount, id string) bool {
	if id == "" {
		return true
	}
	for _, a := range accs {
		if a.acc.ID == id {
			return true
		}
	}
	return false
}

// accountChips is the account filter: shown when at least two accounts are
// listed, one chip per account plus Todos los perfiles.
func (v *View) accountChips(c *ui.Context, t *kit.Tokens, accs []accountCount) {
	if len(accs) < 2 {
		return
	}
	ui.Row(c.Key("accounts")).Gap(8).Wrap().GapY(8).AlignItems(ui.Center).Children(func() {
		cc := c.Key("accounts")
		if kit.Chip(cc.Key("all"), "Todos los perfiles", v.account == "", false).Clicked() {
			v.account = ""
		}
		for _, ac := range accs {
			k := cc.Key("acc:" + ac.acc.ID)
			label := app.AccountName(ac.acc) + " · " + itoa(ac.n)
			if accountFilterChip(k, t, label, app.AccountColor(ac.acc), v.account == ac.acc.ID).Clicked() {
				if v.account == ac.acc.ID {
					v.account = ""
				} else {
					v.account = ac.acc.ID
				}
			}
		}
	})
}

// accountFilterChip is a filter chip with a dot in the account colour.
func accountFilterChip(c *ui.Context, t *kit.Tokens, label string, col ui.Color, selected bool) ui.Element {
	b := ui.ButtonBase(c).Label(label).Height(34).Padding(0, 14).Gap(7).Radius(17).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Selected(selected)
	if selected {
		b.Border(1, col).Background(col.Alpha(0.18)).TextColor(t.Text)
	} else {
		b.Border(1, t.Border).TextColor(t.Muted)
		if b.Hovered() {
			b.Background(t.Surface).TextColor(t.Text)
		}
	}
	b.Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Background(col)
		ui.Text(c, label).FontSize(13).FontWeight(500).SingleLine()
	})
	return b
}

// accountStripe draws the account colour on the left edge of a card.
func accountStripe(c *ui.Context, s backend.Session) {
	if acc := app.AccountOf(s); acc != nil {
		kit.AccountStripe(c, app.AccountColor(acc))
	}
}

// accountGroups renders the Perfil grouping: host + account, sessions
// without an account in Sin perfil (after the account groups).
func (v *View) accountGroups(c *ui.Context, t *kit.Tokens, visible []entry, show func(app.Group) bool, open string) {
	var shown []entry
	for _, e := range visible {
		if show(e.g) {
			shown = append(shown, e)
		}
	}
	v.groupList(c, t, buildAccountGroups(shown), open)
}

// buildAccountGroups groups entries per host + account id. Order: by
// account name (Sin perfil last), then host; sessions alphabetical.
func buildAccountGroups(entries []entry) []*projGroup {
	byKey := map[string]*projGroup{}
	var order []*projGroup
	for _, e := range entries {
		acc := app.AccountOf(e.s)
		id := ""
		if acc != nil {
			id = acc.ID
		}
		full := e.s.HostID + "|acc:" + id
		g := byKey[full]
		if g == nil {
			g = &projGroup{key: full, host: e.s.HostID, label: app.AccountName(acc), accountGroup: true, account: acc}
			byKey[full] = g
			order = append(order, g)
		}
		g.entries = append(g.entries, e)
		if e.g == app.GroupNeedsAnswer {
			g.waiting++
		}
		if e.s.Updated.After(g.updated) {
			g.updated = e.s.Updated
		}
	}
	for _, g := range order {
		sortEntries(g.entries)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if (a.account == nil) != (b.account == nil) {
			return a.account != nil
		}
		if la, lb := strings.ToLower(a.label), strings.ToLower(b.label); la != lb {
			return la < lb
		}
		return a.host < b.host
	})
	return order
}
