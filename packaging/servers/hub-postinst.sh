#!/bin/sh
# postinst of the agentd-hub .deb (packaging/nfpm-hub.yaml).
# Creates the system user and its state dir; never enables or starts the
# service (it needs `agentd-hub init` first; the unit's ConditionPathExists
# keeps it from crash-looping before that); on an upgrade, restarts it only
# if it is running.
set -e

case "$1" in
configure)
	if ! getent passwd agentd-hub >/dev/null; then
		adduser --system --group --home /var/lib/agentd-hub agentd-hub >/dev/null
	fi
	install -d -m 0700 -o agentd-hub -g agentd-hub /var/lib/agentd-hub
	chown root:root /etc/agentd-hub /etc/agentd-hub/secrets
	chmod 0700 /etc/agentd-hub
	chmod 0600 /etc/agentd-hub/secrets
	if [ -d /run/systemd/system ]; then
		systemctl daemon-reload >/dev/null 2>&1 || true
		if [ -n "$2" ]; then
			if command -v deb-systemd-invoke >/dev/null 2>&1; then
				deb-systemd-invoke try-restart agentd-hub.service >/dev/null 2>&1 || true
			else
				systemctl try-restart agentd-hub.service >/dev/null 2>&1 || true
			fi
		fi
	fi
	if [ ! -e /var/lib/agentd-hub/hub.db ]; then
		cat <<'MSG'

agentd-hub is installed but NOT initialised nor enabled. Next steps:
  1. sudoedit /etc/agentd-hub/secrets     # AGENTD_HUB_JOIN_TOKEN=<a relay join token>
  2. sudo -u agentd-hub agentd-hub init --state /var/lib/agentd-hub \
       --team <name> --relay https://<relay domain> --join-token-env AGENTD_HUB_JOIN_TOKEN
     (prints the one-use bootstrap invite for the first admin; valid 1h, --ttl to change)
  3. sudo systemctl enable --now agentd-hub
  4. On the first admin's host: agentd team join '<invite link>', then sign the
     genesis roster from that admin's app. Logs: journalctl -u agentd-hub

MSG
	fi
	;;
esac
exit 0
