#!/bin/sh
# prerm of the agentd-relay .deb: stop the service when the package is removed
# (an upgrade restarts it from postinst instead).
set -e
if [ "$1" = remove ] && [ -d /run/systemd/system ]; then
	if command -v deb-systemd-invoke >/dev/null 2>&1; then
		deb-systemd-invoke stop agentd-relay.service >/dev/null 2>&1 || true
	else
		systemctl stop agentd-relay.service >/dev/null 2>&1 || true
	fi
fi
exit 0
