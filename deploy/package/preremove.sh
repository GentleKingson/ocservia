#!/bin/sh
set -eu
# Upgrades (Debian upgrade / RPM remaining instance count) keep all state.
case "${1:-}" in
  remove|0)
    /usr/sbin/ocservia-agent-uninstall --package-preremove "$1"
    ;;
esac
