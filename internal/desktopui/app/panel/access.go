package panel

import (
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// accessRequestCard is a person or a device asking to join a team I
// administer ("Solicitud de acceso"). Approving signs the next roster with
// this computer's device key and may need areas, so the decision is taken in
// the Equipo area: "Revisar" opens it on that team.
func (v *View) accessRequestCard(c *ui.Context, t *kit.Tokens, r app.AccessRequest, now time.Time) {
	at, _ := team.ParseTime(r.RequestedAt())
	questionBox(c, t, "Solicitud de acceso de "+r.User(), func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, r.Text()).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			head := v.hostLabel(r.HostID)
			if rt := app.RelativeTime(at, now); rt != "" {
				head += " · " + rt
			}
			ui.Text(c, head).FontSize(12).TextColor(t.Muted).SingleLine()
		})
		detail := "Solicitud de acceso · eres administrador de este equipo."
		switch {
		case r.Device != nil:
			name := r.Device.Name
			if name == "" {
				name = r.Device.KID
			}
			detail = "Solicitud de acceso · dispositivo «" + name + "». Apruébalo si es de " + r.Device.User + "."
		case r.Member != nil && r.Member.HostLabel != "":
			detail = "Solicitud de acceso · desde el host " + r.Member.HostLabel + "."
		}
		ui.Text(c, detail).FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4)
		if kit.Button(c.Key("review"), kit.ButtonOpts{Variant: kit.Primary, Label: "Revisar", Height: 36, FontSize: 13,
			Aria: "Revisar la solicitud de " + r.User() + " en " + r.Team}).Clicked() {
			v.a.Navigate(app.TeamPathFor(r.HostID, r.Team))
		}
	})
}
