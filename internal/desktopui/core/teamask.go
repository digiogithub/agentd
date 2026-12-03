package core

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/desktopui/teamadmin"
	"github.com/digiogithub/agentd/internal/desktopui/teamask"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Cross asks (design docs/design/team-channels.md §10, §16.1). The desktop
// builds and signs the review / confirmation with its device key; the daemon
// checks it again and the hub stores it. Texts and signatures are never
// logged here.

// ErrNoDeviceKey is returned when a decision needs the device key and this
// computer has none (or no store).
var ErrNoDeviceKey = errors.New("este equipo no tiene clave de dispositivo: regístralo en Ajustes > Equipos")

// TeamAsks lists the asks of a role as the hub stored them (raw AskInfo).
func (b *Backend) TeamAsks(ctx context.Context, hostID, teamName, role string, states []string) ([]team.AskInfo, error) {
	var res proto.TeamAsksResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		res, err = c.TeamAsks(proto.TeamAsksArgs{Team: teamName, Role: role, States: states})
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]team.AskInfo, 0, len(res.Asks))
	for _, raw := range res.Asks {
		var a team.AskInfo
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// signer loads the device key and the head roster of a team and the ask as the
// daemon has it now (its state decides what may be signed).
func (b *Backend) signer(ctx context.Context, hostID, teamName, ask, role string, states []string) (priv *ecdsa.PrivateKey, head *team.Roster, a *team.AskInfo, err error) {
	if b.opts.DeviceKey == nil {
		return nil, nil, nil, ErrNoDeviceKey
	}
	priv, _, err = b.opts.DeviceKey.Load()
	if errors.Is(err, devicekey.ErrNoKey) {
		return nil, nil, nil, ErrNoDeviceKey
	} else if err != nil {
		return nil, nil, nil, err
	}
	asks, err := b.TeamAsks(ctx, hostID, teamName, role, states)
	if err != nil {
		return nil, nil, nil, err
	}
	for i := range asks {
		if asks[i].Ask == ask {
			a = &asks[i]
		}
	}
	if a == nil {
		return nil, nil, nil, proto.Errorf(proto.CodeConflict, "%v", teamask.ErrStale)
	}
	res, err := b.TeamMembers(ctx, hostID, teamName)
	if err != nil {
		return nil, nil, nil, err
	}
	head, err = teamadmin.ParseHead(res)
	if err != nil {
		return nil, nil, nil, err
	}
	return priv, head, a, nil
}

// TeamAskAnswer signs a review of an ask pending_reviewer and sends it.
func (b *Backend) TeamAskAnswer(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error) {
	priv, head, a, err := b.signer(ctx, hostID, teamName, ask, backend.AskRoleReviewer, reviewerStates)
	if err != nil {
		return nil, err
	}
	review, err := teamask.SignReview(priv, head, a, decision, text, time.Now())
	if err != nil {
		return nil, err
	}
	var out proto.TeamAskStateResult
	err = b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamAskAnswer(a.Team, a.Ask, review, text)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamAskConfirm signs the owner's confirmation (or owner_first
// pre-approval) and sends it.
func (b *Backend) TeamAskConfirm(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error) {
	priv, head, a, err := b.signer(ctx, hostID, teamName, ask, backend.AskRoleOwner, ownerStates)
	if err != nil {
		return nil, err
	}
	confirm, err := teamask.SignConfirm(priv, head, a, decision, text, time.Now())
	if err != nil {
		return nil, err
	}
	var out proto.TeamAskStateResult
	err = b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamAskConfirm(a.Team, a.Ask, confirm, text)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamAskForward re-opens an ask to another reviewer (op team_ask_forward).
func (b *Backend) TeamAskForward(ctx context.Context, hostID, teamName, ask, to string) (*proto.TeamAskResult, error) {
	var out proto.TeamAskResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamAskForward(proto.TeamAskForwardArgs{Team: teamName, Ask: ask, To: to})
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}
