#!/bin/sh
set -eu
# package-native-agent.sh embeds the same CLI for Remove-then-Purge retries.
exec python3 - --package-postremove "$@" <<'OCSERVIA_UNINSTALL_PY'
# Embedded implementation
OCSERVIA_UNINSTALL_PY
