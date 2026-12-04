package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
)

func TestTeamErrorText(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want []string
	}{
		{&proto.RemoteError{Msg: "team_status: only a human may use team ops", Code: proto.CodeForbidden},
			[]string{"no como persona", "menú de aplicaciones"}},
		{&proto.RemoteError{Msg: "roster_propose: forks", Code: proto.CodeConflict}, []string{"El equipo cambió", "Actualizar", "detalle: roster_propose: forks"}},
		{&proto.RemoteError{Msg: "team acme: this daemon is not in the roster yet", Code: proto.CodeNotReady}, []string{"aún no está en el roster"}},
		{&proto.RemoteError{Msg: "team_invite: admins only", Code: proto.CodeForbidden}, []string{"administrador"}},
		{&proto.RemoteError{Msg: "unknown op \"team_groups\"", Code: proto.CodeInvalid}, []string{"actualízalo"}},
		{errors.New("este equipo no tiene clave de dispositivo"), []string{"este equipo no tiene clave de dispositivo"}},
	} {
		got := TeamErrorText(tc.err)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%v: %q lacks %q", tc.err, got, w)
			}
		}
		if strings.Contains(got, "menú cambió") || strings.Contains(got, "medio escribir") {
			t.Errorf("%v: act wording in %q", tc.err, got)
		}
	}
	if !strings.Contains(SessionIdentityText("claude@x"), "«claude@x»") {
		t.Fatal("session name missing")
	}
}
