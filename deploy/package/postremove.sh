#!/bin/sh
set -eu
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
fi
# Embed the shared implementation when packaging: postrm must work after dpkg
# has removed the binaries, including a later purge of a removed package.
if [ "${1:-}" = purge ] && [ "${OCSERVIA_LIFECYCLE_CHILD:-}" != 1 ]; then
  exec python3 - --package-postremove "$@" <<'OCSERVIA_UNINSTALL'
@UNINSTALL@
OCSERVIA_UNINSTALL
fi
