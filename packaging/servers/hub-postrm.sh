#!/bin/sh
# postrm of the agentd-hub .deb. purge: drop the enablement symlink. The team
# state in /var/lib/agentd-hub (hub host key, roster chain, audit log) is NOT
# deleted: losing it loses the team. Remove it by hand when the team is gone.
set -e
case "$1" in
purge)
	rm -f /etc/systemd/system/multi-user.target.wants/agentd-hub.service
	rmdir /etc/agentd-hub 2>/dev/null || true
	if [ -d /var/lib/agentd-hub ]; then
		echo "agentd-hub: team state kept in /var/lib/agentd-hub (remove it by hand if the team is gone)."
	fi
	;;
esac
if [ -d /run/systemd/system ]; then
	systemctl daemon-reload >/dev/null 2>&1 || true
fi
exit 0
