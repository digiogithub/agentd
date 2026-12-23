package teams_test

import (
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	_ "github.com/digiogithub/agentd/internal/desktopui/app/settings"
	"github.com/digiogithub/agentd/internal/desktopui/app/teams"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// open starts the app, lets seed adjust the fake (with the desktop device key
// created) and shows the page.
func open(t *testing.T, seed func(e *apptest.Env, info devicekey.Info)) *apptest.Env {
	t.Helper()
	e := apptest.New(t, "", 1400, 2800)
	k, info, err := e.A.DeviceKey.Create("test")
	if err != nil || k == nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(e, info)
	}
	e.A.Navigate(teams.Path)
	e.Settle()
	return e
}

// adminSeed makes the desktop key an admin device of acme on estudio, with a
// pending member beto (and his device) and a pending device of ana.
func adminSeed(e *apptest.Env, info devicekey.Info) {
	k, _, _ := e.A.DeviceKey.Load()
	betoDev, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&betoDev.PublicKey)
	anaDev, _ := team.GenerateDeviceKey()
	anaSPKI, _ := team.MarshalPublicKey(&anaDev.PublicKey)
	err := e.F.SeedTeam(fake.TeamSeed{Host: "estudio", Team: "acme", User: "jose", HostKey: fake.FakeHostKey(1), HostLabel: "estudio",
		Admin: k,
		Members: []team.Member{{User: "ana", Display: "Ana", Role: team.RoleMember, Areas: []string{"db", "infra/*"},
			Hosts: []team.Host{{Key: fake.FakeHostKey(40), Label: "ana-laptop"}}}},
		PendingMembers: []proto.TeamPendingMember{{User: "beto", Display: "Beto", HostKey: fake.FakeHostKey(80), HostLabel: "beto-pc"}},
		PendingDevices: []proto.TeamPendingDevice{
			{User: "beto", KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "Pixel de Beto", HW: true, Level: "strongbox"},
			{User: "ana", KID: team.KeyID(anaSPKI), Pub: team.EncodeB64(anaSPKI), Name: "Portátil de Ana", Level: "software"},
		}})
	if err != nil {
		e.T.Fatal(err)
	}
}

func TestListsTeamsAndMembers(t *testing.T) {
	e := open(t, nil)
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Ana") }) {
		t.Fatalf("roster not shown; texts %q", e.UI.Texts())
	}
	e.Has("Equipo", "acme", "en línea", "administrador", "roster v1", "Usuario jose",
		"ana", "miembro", "Áreas: db, infra/*", "Hosts: ana-laptop", "Dispositivos: fake admin (admin)",
		"Miembro pendiente: beto", "labs", "pendiente", "Sin roster",
		"CLAVE DE ESTE EQUIPO", "Unirse con enlace", "Registrar este equipo")
}

func TestNonAdminExplained(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: beto") })
	if !containsText(e, "no está en el roster de acme") || !containsText(e, "Este ordenador aún no está registrado en el equipo") {
		t.Fatalf("no explanation; texts %q", e.UI.Texts())
	}
	e.Click("Aprobar a beto")
	e.Has("Aprobar a beto")
	if !containsText(e, "pide a un administrador que apruebe el dispositivo") {
		t.Fatalf("dialog without the way out; texts %q", e.UI.Texts())
	}
	e.Click("Confirmar firmar y aprobar")
	if n := len(e.F.TeamProposals()); n != 0 {
		t.Fatalf("a non-admin device proposed %d rosters", n)
	}
}

func TestApproveMemberSignsNextRoster(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: beto") })
	before := e.F.TeamChain("estudio", "acme")
	if before == nil {
		t.Fatal("no chain")
	}
	e.Click("Aprobar a beto")
	e.Has("roster v2")
	e.Click("Confirmar firmar y aprobar")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 })
	props := e.F.TeamProposals()
	if len(props) != 1 || !props[0].Accepted {
		t.Fatalf("proposals %+v", props)
	}
	p := props[0]
	if p.Statement.Version != 2 || p.Statement.Prev != before.Head().Hash() {
		t.Fatalf("statement %+v", p.Statement)
	}
	raw, err := team.DecodeB64(p.Body)
	if err != nil {
		t.Fatal(err)
	}
	signed := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: p.Statement.Team, Version: p.Statement.Version, Prev: p.Statement.Prev,
			Body: p.Statement.Body, IssuedAt: p.Statement.IssuedAt},
		Signature: team.Signature{KID: p.Statement.KID, Sig: p.Statement.Sig}}
	if err := signed.Verify(before.Head().Body.AdminResolver()); err != nil {
		t.Fatalf("VerifyStatement: %v", err)
	}
	if err := before.Accept(signed, raw); err != nil {
		t.Fatalf("Chain.Accept: %v", err)
	}
	m, ok := before.Head().Body.MemberByUser("beto")
	if !ok || m.Role != team.RoleMember || len(m.Hosts) != 1 || m.Hosts[0].Key != fake.FakeHostKey(80) || m.Hosts[0].Label != "beto-pc" {
		t.Fatalf("member %+v", m)
	}
	if len(m.Devices) != 1 || m.Devices[0].Name != "Pixel de Beto" || m.Devices[0].Admin || !m.Devices[0].HW {
		t.Fatalf("devices %+v", m.Devices)
	}
	// The page reloads: roster v2 with beto, no pending member.
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("roster v2") && !e.UI.HasText("Miembro pendiente: beto") }) {
		t.Fatalf("page not refreshed; texts %q", e.UI.Texts())
	}
}

func TestApproveDevice(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Dispositivo pendiente de ana") })
	e.Has("Dispositivo pendiente de ana: Portátil de Ana")
	kid := ""
	for _, d := range []string{"ana"} {
		res, _ := e.F.TeamPending(nil, "estudio", "acme")
		for _, pd := range res.Devices {
			if pd.User == d {
				kid = pd.KID
			}
		}
	}
	e.Click("Aprobar dispositivo " + kid)
	e.Click("Confirmar firmar y aprobar")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 })
	c := e.F.TeamChain("estudio", "acme")
	if c == nil || c.Head().Body.Version != 2 {
		t.Fatalf("chain %+v", c)
	}
	_, d, ok := c.Head().Body.DeviceByKID(kid)
	if !ok || d.Admin {
		t.Fatalf("device %+v ok=%v", d, ok)
	}
}

func TestGenesisCreatesTeam(t *testing.T) {
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		if err := e.F.SeedTeam(fake.TeamSeed{Host: "vps-hetzner", Team: "labs", User: "dev", HostKey: fake.FakeHostKey(120), HostLabel: "vps"}); err != nil {
			e.T.Fatal(err)
		}
	})
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Crear equipo labs") })
	e.Click("Crear equipo labs")
	e.Click("Confirmar firmar y crear")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 })
	props := e.F.TeamProposals()
	if len(props) != 1 || !props[0].Accepted || props[0].Statement.Version != 1 || props[0].Statement.Prev != "-" {
		t.Fatalf("proposals %+v", props)
	}
	p := props[0]
	raw, _ := team.DecodeB64(p.Body)
	signed := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: p.Statement.Team, Version: 1, Prev: "-", Body: p.Statement.Body, IssuedAt: p.Statement.IssuedAt},
		Signature:       team.Signature{KID: p.Statement.KID, Sig: p.Statement.Sig}}
	h, err := team.StatementHash(signed.RosterStatement)
	if err != nil {
		t.Fatal(err)
	}
	c, err := team.VerifyGenesis(signed, raw, h)
	if err != nil {
		t.Fatalf("VerifyGenesis: %v", err)
	}
	m, ok := c.Head().Body.MemberByUser("dev")
	_, info, _ := e.A.DeviceKey.Load()
	if !ok || m.Role != team.RoleAdmin || m.Hosts[0].Key != fake.FakeHostKey(120) || len(m.Devices) != 1 || m.Devices[0].KID != info.KID || !m.Devices[0].Admin {
		t.Fatalf("genesis member %+v", m)
	}
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("roster v1") && !e.UI.HasText("Crear equipo labs") }) {
		t.Fatalf("page not refreshed; texts %q", e.UI.Texts())
	}
}

func TestGenesisReportsMissingHostKey(t *testing.T) {
	e := open(t, nil) // labs reports no host_key (older daemon)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Crear equipo labs") })
	e.Click("Crear equipo labs")
	e.Click("Confirmar firmar y crear")
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("actualiza el daemon") })
	e.Has("actualiza el daemon")
	if len(e.F.TeamProposals()) != 0 {
		t.Fatal("proposed a guessed genesis")
	}
}

func TestRegisterDevice(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Registrar este equipo en labs") })
	e.Click("Registrar este equipo en labs")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamCalls()) > 0 })
	_, info, _ := e.A.DeviceKey.Load()
	calls := e.F.TeamCalls()
	if len(calls) != 1 || calls[0].Op != "device_add" || calls[0].Args[0] != info.KID || calls[0].Team != "labs" {
		t.Fatalf("calls %+v", calls)
	}
	e.Has("Equipo registrado (" + info.KID + "): pending")
}

func TestKeyCreatedOnRegister(t *testing.T) {
	e := apptest.New(t, teams.Path, 1400, 2800)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Registrar este equipo en labs") })
	e.Has("Este equipo aún no tiene clave de dispositivo")
	e.Click("Registrar este equipo en labs")
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Clave de dispositivo: k") })
	if _, _, err := e.A.DeviceKey.Load(); err != nil {
		t.Fatalf("key not created: %v", err)
	}
	var _ devicekey.Store = e.A.DeviceKey
}

func TestJoinWithLink(t *testing.T) {
	e := open(t, nil)
	link := team.Invite{RelayURL: "wss://relay.example", Route: strings.Repeat("a", 26), HubKey: make([]byte, 32), ID: "0011223344556677",
		Code: make([]byte, 32), Team: "nuevo", Genesis: team.HashHex([]byte("g"))}.String()
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Unirse con enlace en vps-hetzner") })
	e.Click("Unirse con enlace en vps-hetzner")
	e.Fill("Enlace de invitación", link)
	e.Click("Confirmar unirse")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamCalls()) > 0 })
	calls := e.F.TeamCalls()
	if len(calls) != 1 || calls[0].Op != "join" || calls[0].Team != "nuevo" || calls[0].HostID != "vps-hetzner" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestJoinBadLinkShowsError(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Unirse con enlace en vps-hetzner") })
	e.Click("Unirse con enlace en vps-hetzner")
	e.Fill("Enlace de invitación", "https://example.com")
	e.Click("Confirmar unirse")
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("not an agentd team link") })
	e.Has("not an agentd team link")
}

func TestInviteShowsLink(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Invitar a acme") })
	e.Click("Invitar a acme")
	e.Click("Crear invitación")
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Copiar enlace") })
	e.Has("Copiar enlace", "agentd://team?")
	calls := e.F.TeamCalls()
	if len(calls) != 1 || calls[0].Op != "invite" || calls[0].Args[0] != "member" || calls[0].Args[1] != "10m" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestPauseResume(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Pausar acme") })
	e.Click("Pausar acme")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Reanudar acme") && e.UI.HasText("en pausa") }) {
		t.Fatalf("not paused; texts %q", e.UI.Texts())
	}
	e.Click("Reanudar acme")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Pausar acme") }) {
		t.Fatalf("not resumed; texts %q", e.UI.Texts())
	}
}

func TestRelayHostWithoutTeamCap(t *testing.T) {
	e := open(t, nil)
	e.Has("nube")
	// nube is an operate owner device: team ops are allowed; its list is empty.
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Sin equipos enlazados") })
	e.Has("Sin equipos enlazados")
}

func TestOutboxReviewApproveAndDrop(t *testing.T) {
	e := open(t, func(e *apptest.Env, _ devicekey.Info) {
		if err := e.F.SeedTeamOutbox("estudio", "acme", []proto.TeamOutboxItem{
			{ID: 7, Team: "acme", Name: "pando@agentd", To: "acme/ana", Subject: "Esquema del buzón", Body: "¿Puedes revisar la migración v4 antes de publicarla?"},
			{ID: 8, Team: "acme", Name: "claude@webapp", To: "acme/#backend", Body: "Despliego en 5 min"},
		}); err != nil {
			e.T.Fatal(err)
		}
	})
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("SALIDA PENDIENTE") }) {
		t.Fatalf("outbox not shown; texts %q", e.UI.Texts())
	}
	e.Has("SALIDA PENDIENTE", "pando@agentd → acme/ana", "Esquema del buzón", "¿Puedes revisar la migración v4 antes de publicarla?",
		"claude@webapp → acme/#backend", "Despliego en 5 min")
	e.Click("Descartar mensaje 8")
	e.Click("Aprobar mensaje 7")
	got := e.F.TeamReviews()
	if len(got) != 2 || got[0] != (fake.TeamReviewCall{HostID: "estudio", ID: 8, Action: proto.TeamReviewDrop}) ||
		got[1] != (fake.TeamReviewCall{HostID: "estudio", ID: 7, Action: proto.TeamReviewApprove}) {
		t.Fatalf("reviews %+v", got)
	}
	if !e.Eventually(3*time.Second, func() bool { return !e.UI.HasText("SALIDA PENDIENTE") }) {
		t.Errorf("outbox still shown after reviewing; texts %q", e.UI.Texts())
	}
}

func TestOutboxReviewErrorToasts(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("SALIDA PENDIENTE") })
	// The message vanished (reviewed elsewhere) before the click.
	if err := e.F.SeedTeamOutbox("estudio", "acme", nil); err != nil {
		t.Fatal(err)
	}
	e.Click("Aprobar mensaje 7")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("No se pudo revisar el mensaje") }) {
		t.Errorf("no error toast; texts %q", e.UI.Texts())
	}
}

// located is a Store that reports where the key lives.
type located struct {
	devicekey.Store
	kind, reason string
}

func (l located) Backend() (string, string) { return l.kind, l.reason }

func TestKeyLocationNote(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{
		{devicekey.BackendKeychain, "Guardada en el llavero del sistema"},
		{devicekey.BackendFile, "guardada en un fichero (no hay llavero del sistema disponible)"},
	} {
		e := apptest.New(t, "", 1400, 2800)
		m := devicekey.NewMemory()
		if _, _, err := m.Create("t"); err != nil {
			t.Fatal(err)
		}
		e.A.DeviceKey = located{Store: m, kind: tc.kind}
		e.A.Navigate(teams.Path)
		e.Settle()
		e.Has(tc.want)
	}
}

func TestAddChannelSignsNextRoster(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("CANALES") })
	// No roster channel yet, but each group brings its own channel.
	if e.UI.HasText("#general") || !containsText(e, "canal del grupo Backend (creado con el grupo") {
		t.Fatalf("channels; texts %q", e.UI.Texts())
	}
	e.Click("Añadir canal a acme")
	e.Has("roster v2")
	e.Fill("Nombre del canal", "general")
	e.Click("Confirmar firmar y añadir canal")
	e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 })
	props := e.F.TeamProposals()
	if len(props) != 1 || !props[0].Accepted || props[0].Statement.Version != 2 {
		t.Fatalf("proposals %+v", props)
	}
	c := e.F.TeamChain("estudio", "acme")
	if ch := c.Head().Body.Channels; len(ch) != 1 || ch[0].Name != "general" {
		t.Fatalf("channels %+v", ch)
	}
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("#general") && e.UI.HasText("todo el equipo") }) {
		t.Fatalf("channel not listed; texts %q", e.UI.Texts())
	}
}

func TestNonAdminCannotAddChannel(t *testing.T) {
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		boss, _ := team.GenerateDeviceKey()
		spki, _ := team.MarshalPublicKey(&boss.PublicKey)
		adm := team.Member{User: "boss", Role: team.RoleAdmin, Hosts: []team.Host{{Key: fake.FakeHostKey(9), Label: "boss-pc"}},
			Devices: []team.Device{{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "boss", Level: team.LevelSoftware, Admin: true}}}
		if err := e.F.SeedTeam(fake.TeamSeed{Host: "estudio", Team: "solo", User: "luis", Role: team.RoleMember, HostKey: fake.FakeHostKey(7),
			HostLabel: "estudio", Admin: boss, Members: []team.Member{adm}}); err != nil {
			e.T.Fatal(err)
		}
	})
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("solo") && e.UI.HasText("CANALES") })
	if e.UI.HasText("Añadir canal a solo") {
		t.Fatal("a member sees Añadir canal")
	}
}

func groupCalls(e *apptest.Env) []fake.TeamGroupCall { return e.F.TeamGroupCalls() }

func TestGroupsListed(t *testing.T) {
	e := open(t, nil)
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("GRUPOS") && e.UI.HasText("Plataforma") }) {
		t.Fatalf("groups not shown; texts %q", e.UI.Texts())
	}
	e.Has("Backend", "con aprobación", "Documentación", "abierto", "cerrado", "del roster", "tú: propietario", "tú: miembro",
		"propietarios: jose", "2 miembros", "Miembros: ana, jose", "Fijados por el roster: ana, jose", "#backend", "Crear grupo",
		"El roster te fija en este grupo: solo un admin puede sacarte.")
}

func TestGroupJoinLeaveAndRequests(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Documentación") })
	// Open group: join at once, then leave.
	e.Click("Unirme al grupo Documentación")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Salir del grupo Documentación") }) {
		t.Fatalf("join not reflected; texts %q", e.UI.Texts())
	}
	if c := groupCalls(e); c[len(c)-1].Op != "join" || c[len(c)-1].Group != "docs" {
		t.Fatalf("calls %+v", c)
	}
	e.Click("Salir del grupo Documentación")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Unirme al grupo Documentación") }) {
		t.Fatalf("leave not reflected")
	}
	// jose owns backend: beto's request is decided here.
	e.Has("@beto pide entrar")
	e.Click("Aprobar a beto en Backend")
	if !e.Eventually(3*time.Second, func() bool { return !e.UI.HasText("@beto pide entrar") && e.UI.HasText("3 miembros") }) {
		t.Fatalf("approval not reflected; texts %q", e.UI.Texts())
	}
	if c := groupCalls(e); c[len(c)-1].Op != "approve" || c[len(c)-1].User != "beto" {
		t.Fatalf("calls %+v", c)
	}
}

func TestGroupApprovalJoinIsARequest(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Documentación") })
	if err := e.F.SeedTeamGroups("estudio", "acme", []proto.TeamGroup{{Name: "ops", Display: "Operaciones", Join: proto.TeamGroupJoinApproval,
		Owners: []string{"ana"}, Members: []string{"ana"}}}); err != nil {
		t.Fatal(err)
	}
	e.Click("Actualizar")
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Solicitar unirme al grupo Operaciones") })
	e.Click("Solicitar unirme al grupo Operaciones")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Retirar solicitud") && e.UI.HasText("tú: solicitado") }) {
		t.Fatalf("request not reflected; texts %q", e.UI.Texts())
	}
	e.Click("Retirar la solicitud para Operaciones")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Solicitar unirme al grupo Operaciones") }) {
		t.Fatalf("withdraw not reflected")
	}
}

func TestCreateGroupDialog(t *testing.T) {
	e := open(t, nil)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Crear grupo") })
	e.Click("Crear grupo en acme")
	e.Has("Quién entra", "Cualquier miembro del equipo se une directamente.")
	// The confirm needs a valid, free name.
	e.Fill("Nombre (a-z, 0-9, . _ -)", "Mal Nombre")
	e.Has("El nombre usa a-z, 0-9, punto, guion y guion bajo (hasta 64).")
	e.Click("Cancelar")
	e.Click("Crear grupo en acme")
	e.Fill("Nombre (a-z, 0-9, . _ -)", "backend")
	e.Has("Ya hay un grupo o canal con ese nombre.")
	e.Click("Cancelar")
	e.Click("Crear grupo en acme")
	e.Fill("Nombre (a-z, 0-9, . _ -)", "ops-db")
	e.Fill("Nombre visible (opcional)", "Operaciones DB")
	e.Click("Aprobación")
	e.Click("Confirmar firmar y crear grupo")
	if !e.Eventually(3*time.Second, func() bool { return len(groupCalls(e)) > 0 && !e.UI.HasText("Firmar y crear") }) {
		t.Fatalf("group not listed; texts %q", e.UI.Texts())
	}
	c := groupCalls(e)
	if l := c[len(c)-1]; l.Op != "create" || l.Group != "ops-db" || l.Display != "Operaciones DB" || l.Join != proto.TeamGroupJoinApproval {
		t.Fatalf("calls %+v", c)
	}
	e.Has("con aprobación", "tú: propietario")
}

func TestGroupsEmptyState(t *testing.T) {
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		k, _, _ := e.A.DeviceKey.Load()
		// labs on vps-hetzner has no groups (never seeded) but a roster.
		_ = e.F.SeedTeam(fake.TeamSeed{Host: "vps-hetzner", Team: "labs", User: "dev", Role: team.RoleAdmin, HostKey: fake.FakeHostKey(3), HostLabel: "vps", Admin: k})
	})
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("labs") })
	e.Has("Aún no hay grupos.")
}

// TestSessionIdentityBanner: when the daemon resolves the app as a session
// (started from an agent's terminal) a persistent banner says what to do.
func TestSessionIdentityBanner(t *testing.T) {
	e := open(t, nil)
	e.F.SetAsSession("estudio", "claude@agentd")
	if !e.Eventually(3*time.Second, func() bool { return containsText(e, "la sesión «claude@agentd»") }) {
		t.Fatalf("no banner; texts %q", e.UI.Texts())
	}
	if !containsText(e, "menú de aplicaciones") {
		t.Fatalf("banner without the way out; texts %q", e.UI.Texts())
	}
	e.F.SetAsSession("estudio", "")
	if !e.Eventually(3*time.Second, func() bool { return !containsText(e, "claude@agentd") }) {
		t.Fatal("banner stays after the identity is human again")
	}
}

func containsText(e *apptest.Env, sub string) bool {
	for _, s := range e.UI.Texts() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// TestPromoteDeviceSignsNextRoster: an admin device of the desktop marks a
// non-admin device of an admin member (as the mobile app approves them) as
// admin, signing roster v2.
func TestPromoteDeviceSignsNextRoster(t *testing.T) {
	luisDev, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&luisDev.PublicKey)
	kid := team.KeyID(spki)
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		k, _, _ := e.A.DeviceKey.Load()
		if err := e.F.SeedTeam(fake.TeamSeed{Host: "estudio", Team: "acme", User: "jose", HostKey: fake.FakeHostKey(1), HostLabel: "estudio",
			Admin: k,
			Members: []team.Member{{User: "luis", Role: team.RoleAdmin, Hosts: []team.Host{{Key: fake.FakeHostKey(60), Label: "luis-pc"}},
				Devices: []team.Device{{KID: kid, Pub: team.EncodeB64(spki), Name: "Escritorio de Luis"}}}}}); err != nil {
			e.T.Fatal(err)
		}
	})
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Hacer administrador") }) {
		t.Fatalf("no promote button; texts %q", e.UI.Texts())
	}
	e.Click("Hacer administrador el dispositivo Escritorio de Luis")
	e.Click("Confirmar hacer administrador")
	if !e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 }) {
		t.Fatal("no proposal")
	}
	p := e.F.TeamProposals()[0]
	if !p.Accepted || p.Statement.Version != 2 {
		t.Fatalf("proposal %+v", p)
	}
	head := e.F.TeamChain("estudio", "acme").Head()
	if _, d, ok := head.Body.DeviceByKID(kid); !ok || !d.Admin {
		t.Fatalf("device not admin in v2: %+v", d)
	}
}

// TestPendingRefreshesWithoutActualizar: a member that redeems an invite
// while the page is open shows up by itself (team.pending → live teams →
// reload).
func TestPendingRefreshesWithoutActualizar(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: beto") })
	if err := e.F.AddPendingMember("estudio", "acme", proto.TeamPendingMember{User: "carla", Display: "Carla",
		HostKey: fake.FakeHostKey(90), HostLabel: "carla-pc"}); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: carla") }) {
		t.Fatalf("new pending member not shown; texts %q", e.UI.Texts())
	}
}

// TestNoChannelsExplained: a team with no roster channel and no group says
// how to get one.
func TestNoChannelsExplained(t *testing.T) {
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		k, _, _ := e.A.DeviceKey.Load()
		if err := e.F.SeedTeam(fake.TeamSeed{Host: "estudio", Team: "solo", User: "jose", HostKey: fake.FakeHostKey(1), HostLabel: "estudio", Admin: k}); err != nil {
			e.T.Fatal(err)
		}
	})
	if !e.Eventually(3*time.Second, func() bool { return containsText(e, "crea un grupo (cada grupo trae su canal)") }) {
		t.Fatalf("texts %q", e.UI.Texts())
	}
}

func TestEquipoSidebarEntry(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 1600)
	if !e.Eventually(3*time.Second, func() bool { return e.A.Live.TeamsLoaded }) {
		t.Fatal("teams never loaded")
	}
	ar, ok := app.Lookup("teams")
	if !ok || ar.Section != app.SectionBottom || ar.Title != "Equipo" || ar.Path != teams.Path {
		t.Fatalf("area %+v", ar)
	}
	// Ordered right above Ajustes.
	var bottom []string
	for _, x := range app.Areas() {
		if x.Section == app.SectionBottom {
			bottom = append(bottom, x.ID)
		}
	}
	if len(bottom) < 2 || bottom[0] != "teams" || bottom[1] != "settings" {
		t.Errorf("bottom entries %v", bottom)
	}
	// The seed: beto's access request to acme (jose is an admin) and beto's
	// request for the group backend that jose owns.
	if !ar.Shown(e.A) || ar.Badge(e.A) != 2 {
		t.Errorf("shown %v badge %d", ar.Shown(e.A), ar.Badge(e.A))
	}
	if _, ok := e.UI.Find("Equipo"); !ok {
		t.Errorf("no sidebar entry; texts %q", e.UI.Texts())
	}
	e.Click("Equipo")
	if p := e.A.Router.Path(); p != teams.Path {
		t.Fatalf("path %q", p)
	}
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: beto") })
	e.Has("SOLICITUDES PENDIENTES", "MIEMBROS", "GRUPOS", "CANALES", "ESTE DISPOSITIVO Y AJUSTES")

	// Without teams the entry goes away; Ajustes leads to create or join one.
	e.F.ClearTeams()
	if !e.Eventually(3*time.Second, func() bool { return !ar.Shown(e.A) }) {
		t.Fatal("entry still shown without teams")
	}
	e.A.Navigate("/settings")
	e.Settle()
	if _, ok := e.UI.Find("Equipo"); ok {
		t.Errorf("sidebar entry without teams; texts %q", e.UI.Texts())
	}
	e.Click("Equipos, crear un equipo o unirse con un enlace")
	if p := e.A.Router.Path(); p != teams.SettingsPath {
		t.Fatalf("path %q", p)
	}
	e.Has("Equipos", "Crea un equipo o únete con un enlace de invitación", "Unirse con enlace")
	e.Click("Volver")
	if p := e.A.Router.Path(); p != "/settings" {
		t.Errorf("back went to %q", p)
	}
}

func TestEquipoOpensOnRequestedTeam(t *testing.T) {
	e := apptest.New(t, "", 1400, 2800)
	e.A.Navigate(app.TeamPathFor("estudio", "acme"))
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Miembro pendiente: beto") }) {
		t.Fatalf("team not shown; texts %q", e.UI.Texts())
	}
	// Ajustes points to the Equipo area while a team exists.
	e.A.Navigate("/settings")
	e.Settle()
	e.Click("Equipo, en la barra lateral: miembros, grupos y canales")
	if p := e.A.Router.Path(); p != teams.Path {
		t.Errorf("path %q", p)
	}
}

// TestUnlink: the only admin host needs a second, explicit confirmation.
func TestUnlink(t *testing.T) {
	e := open(t, adminSeed)
	e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Desvincular acme") })
	if !containsText(e, "en relay.example.com") {
		t.Fatalf("hub not shown; texts %q", e.UI.Texts())
	}
	e.Click("Desvincular acme")
	e.Has("Desvincular «acme»")
	e.Click("Confirmar desvincular")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Desvincular de todos modos") }) {
		t.Fatalf("no second confirmation; texts %q", e.UI.Texts())
	}
	for _, c := range e.F.TeamCalls() {
		if strings.HasPrefix(c.Op, "unlink") {
			t.Fatalf("unlinked without force: %+v", c)
		}
	}
	e.Click("Confirmar desvincular")
	if !e.Eventually(3*time.Second, func() bool {
		calls := e.F.TeamCalls()
		return len(calls) > 0 && calls[len(calls)-1].Op == "unlink-force" && !e.UI.HasText("Pausar acme")
	}) {
		t.Fatalf("not unlinked: %+v", e.F.TeamCalls())
	}
}

func TestRememberedProjectsToggleAndForget(t *testing.T) {
	e := open(t, adminSeed)
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("PROYECTOS RECORDADOS") }) {
		t.Fatalf("no projects section; texts %q", e.UI.Texts())
	}
	e.Has("~/src/webapp", "grupo backend · #backend", "Último agente: claude@webapp",
		"Los agentes nuevos de este proyecto se unen al equipo sin preguntar.")
	e.Click("Recordar ~/src/webapp: unirse sin preguntar")
	if !e.Eventually(3*time.Second, func() bool {
		c := e.F.ProjectCalls()
		return len(c) == 1 && c[0] == (fake.ProjectCall{HostID: "estudio", Dir: "~/src/webapp", Op: "set", Remember: false})
	}) {
		t.Fatalf("calls %+v", e.F.ProjectCalls())
	}
	if !e.Eventually(3*time.Second, func() bool {
		return e.UI.HasText("Los agentes nuevos de este proyecto preguntan si se unen al equipo.")
	}) {
		t.Fatalf("toggle not reloaded; texts %q", e.UI.Texts())
	}
	e.Click("Olvidar el proyecto ~/src/webapp")
	e.Has("Olvidar el proyecto")
	e.Click("Confirmar olvidar el proyecto")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Ningún proyecto recordado") }) {
		t.Fatalf("project still listed; texts %q", e.UI.Texts())
	}
	if c := e.F.ProjectCalls(); len(c) != 2 || c[1].Op != "forget" || c[1].Dir != "~/src/webapp" {
		t.Errorf("calls %+v", c)
	}
}

func TestProjectsSectionHiddenOnOlderDaemon(t *testing.T) {
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		adminSeed(e, info)
		e.F.SetAssignUnsupported(true)
	})
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("CANALES") }) {
		t.Fatalf("page not loaded; texts %q", e.UI.Texts())
	}
	if e.UI.HasText("PROYECTOS RECORDADOS") {
		t.Error("projects section shown without the op")
	}
}

// TestHostKeyRotation: a prepared next host key is added under this host's
// member (roster v2); after the daemon commits it the previous key is offered
// for removal (roster v3).
func TestHostKeyRotation(t *testing.T) {
	next := fake.FakeHostKey(7)
	e := open(t, func(e *apptest.Env, info devicekey.Info) {
		adminSeed(e, info)
		e.F.SetTeamHostKeys("estudio", "acme", fake.FakeHostKey(1), next)
	})
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Añadir la clave nueva") }) {
		t.Fatalf("no add-key button; texts %q", e.UI.Texts())
	}
	e.Click("Añadir la clave nueva del host a acme")
	e.Click("Confirmar Añadir la clave nueva del host")
	if !e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 1 }) {
		t.Fatal("no proposal")
	}
	if p := e.F.TeamProposals()[0]; !p.Accepted || p.Statement.Version != 2 {
		t.Fatalf("proposal %+v", p)
	}
	if m, ok := e.F.TeamChain("estudio", "acme").Head().Body.MemberByHostKey(next); !ok || m.User != "jose" {
		t.Fatal("next key not under jose in v2")
	}

	// The daemon committed: the previous key is another host of jose.
	e.F.SetTeamHostKeys("estudio", "acme", next, "")
	e.Click("Actualizar")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Quitar del roster") }) {
		t.Fatalf("no remove button; texts %q", e.UI.Texts())
	}
	e.Click("Quitar el host estudio del roster")
	e.Click("Confirmar Quitar el host «estudio»")
	if !e.Eventually(3*time.Second, func() bool { return len(e.F.TeamProposals()) == 2 }) {
		t.Fatal("no second proposal")
	}
	m, _ := e.F.TeamChain("estudio", "acme").Head().Body.MemberByUser("jose")
	if len(m.Hosts) != 1 || m.Hosts[0].Key != next {
		t.Fatalf("hosts in v3 %+v", m.Hosts)
	}
}
