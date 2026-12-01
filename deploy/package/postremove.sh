#!/bin/sh
set -eu
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
fi
if [ "${1:-}" = purge ]; then
  for path in /etc/ocservia-agent /var/lib/ocservia-agent /var/lib/ocservia-privd \
      /var/lib/ocservia-upgrade /var/lib/ocservia-bootstrap /var/lib/ocservia-vpn-audit \
      /var/cache/ocservia-agent /var/cache/ocservia-upgrade; do
    if [ -e "$path" ]; then
      echo 'Agent data retained. Run the pinned uninstall-node --purge to clean up local data.' >&2
      exit 1
    fi
  done
fi
