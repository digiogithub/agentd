---
created_at: 2026-12-29T21:34:53.2979407Z
updated_at: 2026-12-29T21:34:59.154476607Z
tags:
    - agentd
    - feature
    - delivery
importance: 0.5
---
See repo file docs/plans/agentd/features/delivery-immediate-and-spawn.md (2026-12-29).

# Delivery options: immediate injection and spawn an agent per message

Optional `[delivery]` table (defaults = classic: wait for idle, running agent takes the message):
- `mode = "idle" | "immediate"`: immediate types the notice into a working PTY agent; held back by menu/dialog, starting, draft, recent keystroke; 3 s gap (`delivery.ImmediateGap`). ACP unchanged.
- `on_message = "deliver" | "spawn" | "spawn_if_busy"`: new agent in the recipient's project (FreshCommand drops resume flags), labels `agentd.spawned_from`/`agentd.spawn_msg`, message redirected (`mailbox.Store.Redirect`). Only `delivery.Spawnable` messages (new conversations). `spawn_max` default 3; spawned agents never spawn.
- `sessions` globs limit the options.
- Desktop: Ajustes > Configuración del host > Entrega de mensajes (config_set `delivery`), applied with op upgrade.

Files: internal/config/delivery.go, edit.go; internal/delivery/delivery.go (Policy/Busy/Spawn hooks); internal/daemon/spawn.go, configedit.go; internal/mailbox/teamassign.go Redirect; internal/proto/config.go ConfigDelivery; desktop hostconfig deliveryCard.

Why: user request — busy agents get messages without waiting, or a new agent per message.
Verified: go test ./... incl. new policy, config, spawn unit and fake-agent e2e tests; desktop headless tests.

Links: [[agentd/mailbox-queue_plan.md]], [[agentd/plans/desktop-team-config_plan.md]], [[agentd/features/external-sessions.md]]