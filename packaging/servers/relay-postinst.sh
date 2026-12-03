#!/bin/sh
# postinst of the agentd-relay .deb (packaging/nfpm-relay.yaml).
# Creates the system user and a random join token; never enables or starts
# the service (it needs a TLS mode in /etc/default/agentd-relay first); on an
# upgrade, restarts it only if it is running.
set -e

case "$1" in
configure)
	if ! getent passwd agentd-relay >/dev/null; then
		adduser --system --group --home /var/lib/agentd-relay --no-create-home agentd-relay >/dev/null
	fi
	install -d -m 0700 -o root -g root /etc/agentd-relay
	if [ ! -e /etc/agentd-relay/join-tokens ]; then
		(
			umask 077
			{
				echo "# agentd-relay join tokens: one per line (>= 16 characters)."
				od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
				echo
			} >/etc/agentd-relay/join-tokens
		)
	fi
	if [ -d /run/systemd/system ]; then
		systemctl daemon-reload >/dev/null 2>&1 || true
		if [ -n "$2" ]; then
			# Upgrade: restart only a running service (policy-rc.d aware).
			if command -v deb-systemd-invoke >/dev/null 2>&1; then
				deb-systemd-invoke try-restart agentd-relay.service >/dev/null 2>&1 || true
			else
				systemctl try-restart agentd-relay.service >/dev/null 2>&1 || true
			fi
		fi
	fi
	if [ -z "$2" ]; then
		cat <<'MSG'

agentd-relay is installed but NOT enabled. Next steps:
  1. Choose the listen address and the TLS mode in /etc/default/agentd-relay
     (ACME domain, certificate files, or plain HTTP behind a TLS proxy).
  2. sudo systemctl enable --now agentd-relay
  3. Give hosts the relay URL and a join token from /etc/agentd-relay/join-tokens
     (a random one was generated). Logs: journalctl -u agentd-relay

MSG
	fi
	;;
esac
exit 0
