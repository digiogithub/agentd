#!/bin/sh
# postrm of the agentd-relay .deb. purge: drop the enablement symlink, the
# generated join tokens and the ACME cache. The system user is kept (Debian
# convention: its uid may still own files elsewhere).
set -e
case "$1" in
purge)
	rm -f /etc/systemd/system/multi-user.target.wants/agentd-relay.service
	rm -f /etc/agentd-relay/join-tokens
	rmdir /etc/agentd-relay 2>/dev/null || true
	rm -rf /var/lib/agentd-relay
	;;
esac
if [ -d /run/systemd/system ]; then
	systemctl daemon-reload >/dev/null 2>&1 || true
fi
exit 0
