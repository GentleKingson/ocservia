#!/usr/bin/env bash
# Drive the disposable native package with the real PostgreSQL enrollment fixture.
set -euo pipefail

if [[ ${1:-} != --node ]]; then
  root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
  package="$(realpath "${1:?expected a DEB or RPM}")"
  case "$package" in
    *.deb) image="${AGENT_LIFECYCLE_IMAGE:-ubuntu:24.04}" ;;
    *.rpm) image="${AGENT_LIFECYCLE_IMAGE:-rockylinux:9}" ;;
    *) exit 2 ;;
  esac
  # Retry only the download, never package installation or enrollment side effects.
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    for attempt in 1 2 3; do
      if docker pull "$image"; then break; fi
      if ((attempt == 3)); then exit 1; fi
      sleep "$((attempt * 2))"
    done
  fi
  OCSERV_TEST_NATIVE_CONTAINER="$(docker run --pull=never -d --rm -v "$package:/package:ro" \
    -v "$root/scripts/agent-package-lifecycle-smoke.sh:/lifecycle:ro" \
    -v "$root/deploy/managed-node/uninstall.py:/uninstall-node:ro" \
    -e "FAMILY=${package##*.}" "$image" sleep infinity)"
  export OCSERV_TEST_NATIVE_CONTAINER
  trap 'docker rm -f "$OCSERV_TEST_NATIVE_CONTAINER" >/dev/null' EXIT
  docker exec "$OCSERV_TEST_NATIVE_CONTAINER" bash /lifecycle --node install
  if [[ -n ${OCSERV_TEST_DATABASE_URL:-} ]]; then
    source "$root/scripts/env.sh"
    cd "$root/control-plane"
    go test -tags integration -count=1 ./internal/enrollment -run '^TestEnrollmentBackendIntegration$'
  else
    "$root/scripts/database-postgres-smoke.sh"
  fi
  exit
fi

install_package() {
  if [[ $FAMILY == deb ]]; then dpkg -i /package; else rpm -U --replacepkgs /package; fi
}
identity() {
  runuser -u ocserv-agent -- /usr/libexec/ocservia/ocservia-agent \
    --prepare-enrollment --controller "$(printf 'a%.0s' {1..64})"
}
case "$2" in
  install)
    if [[ $FAMILY == deb ]]; then
      if ! command -v systemctl >/dev/null || ! command -v python3 >/dev/null; then
        apt-get update -qq
        DEBIAN_FRONTEND=noninteractive apt-get install -y -qq python3 systemd curl openssl util-linux diffutils ca-certificates
      fi
    elif ! command -v systemctl >/dev/null || ! command -v python3 >/dev/null; then
      dnf install -y -q --allowerasing python3 systemd curl openssl util-linux diffutils ca-certificates
    fi
    install_package
    ;;
  endpoint) identity ;;
  sign)
    # OpenSSL requires a seekable input for one-shot Ed25519. Only the
    # canonical enrollment request and its signature cross this test boundary.
    umask 077
    input="$(mktemp)"
    trap 'rm -f "$input"' EXIT
    cat >"$input"
    openssl pkeyutl -sign -keyform DER -inkey <(python3 -c '
import sys
from pathlib import Path
sys.stdout.buffer.write(bytes.fromhex("302e020100300506032b657004220420") + Path("/var/lib/ocservia-agent/identity/endpoint.key").read_bytes())') -rawin -in "$input"
    ;;
  remove)
    node="$3" old="$4"
    cat >/etc/ocservia-agent/controller-command-verification-key.pem
    printf 'NODE_ID=%s\nAGENT_ENDPOINT_ID=%s\n' "$node" "$old" >/etc/ocservia-agent/agent.env
    echo 'CONTROLLER_COMMAND_VERIFICATION_KEY_FILE=/etc/ocservia-agent/controller-command-verification-key.pem' >>/etc/ocservia-agent/agent.env
    for file in user-password-seal-private.pem p12-password-seal-private.pem relay-access-token; do
      echo retained >"/etc/ocservia-agent/$file"
    done
    echo retained >/var/lib/ocservia-privd/attestation.key
    runuser -u ocserv-agent -- python3 -c '
import sqlite3
with sqlite3.connect("/var/lib/ocservia-agent/agent.db") as db:
    db.execute("CREATE TABLE command_journal(command_id TEXT PRIMARY KEY)")
    db.execute("INSERT INTO command_journal VALUES (?)", ("retained-command",))'
    echo evidence >/var/lib/ocservia-privd/desired-effects.sqlite3
    echo evidence >/var/lib/ocservia-privd/desired-effects.key
    mkdir -p /etc/ocserv
    echo preserved >/etc/ocserv/sentinel
    mkdir -p /run/ocserv-platform
    echo shared >/run/ocserv-platform/foreign-socket-owner
    echo 'connect-script = /usr/libexec/ocservia/vpn-session-hook' >/etc/ocserv/ocserv.conf
    if /usr/sbin/ocservia-agent-uninstall --remove --yes; then exit 1; fi
    printf '#!/bin/sh\nexec /usr/libexec/ocservia/vpn-session-hook\n' >/root/custom-hook
    chmod 0755 /root/custom-hook
    echo 'disconnect-script = /root/custom-hook' >/etc/ocserv/ocserv.conf
    if /usr/sbin/ocservia-agent-uninstall --remove --yes; then exit 1; fi
    printf '#!/bin/sh\nexit 0\n' >/root/custom-hook
    /usr/sbin/ocservia-agent-uninstall --remove --yes
    test ! -e /usr/sbin/ocservia-agent-uninstall
    test -s /var/lib/ocservia-agent/agent.db
    mv /etc/ocservia-agent/agent.env /root/agent.env
    if install_package; then exit 1; fi
    mv /root/agent.env /etc/ocservia-agent/agent.env
    for file in /var/lib/ocservia-agent/agent.db /var/lib/ocservia-privd/desired-effects.key /var/lib/ocservia-privd/desired-effects.sqlite3; do
      mv "$file" /root/missing
      if install_package; then exit 1; fi
      test ! -e "$file"
      mv /root/missing "$file"
    done
    mv /var/lib/ocservia-privd/desired-effects.{sqlite3,key} /root/
    if install_package; then exit 1; fi
    mv /etc/ocservia-agent/retained-runtime /root/retained-runtime
    if install_package; then exit 1; fi
    mv /root/desired-effects.{sqlite3,key} /var/lib/ocservia-privd/
    install_package
    test "$(identity)" = "$old"
    ;;
  purge)
    ln -s /etc/ocservia-agent/controller-command-verification-key.pem /etc/ocserv/ca.pem
    if python3 /uninstall-node --purge --yes; then exit 1; fi
    if [[ $FAMILY == deb ]]; then
      # prerm only removes the program; retained postrm must protect VPN data.
      if dpkg --purge ocservia-agent; then exit 1; fi
      test -f /etc/ocservia-agent/controller-command-verification-key.pem
      test ! -e /usr/sbin/ocservia-agent-uninstall
    fi
    rm /etc/ocserv/ca.pem
    runuser -u ocserv-agent -- python3 -c '
import sqlite3
with sqlite3.connect("/var/lib/ocservia-vpn-audit/events.sqlite") as db:
    db.execute("CREATE TABLE pending(event_id TEXT PRIMARY KEY, body TEXT NOT NULL)")
    db.execute("INSERT INTO pending VALUES(?,?)", ("pending-event", "{}"))'
    if [[ $FAMILY == deb ]]; then
      if dpkg --purge ocservia-agent; then exit 1; fi
      test -f /var/lib/ocservia-vpn-audit/events.sqlite
    fi
    if python3 /uninstall-node --purge --yes; then exit 1; fi
    test -f /var/lib/ocservia-vpn-audit/events.sqlite
    gpasswd -a nobody ocserv-agent
    if python3 /uninstall-node --purge --yes --accept-audit-loss; then exit 1; fi
    gpasswd -d nobody ocserv-agent
    # Every retry must account for unacknowledged events.
    if python3 /uninstall-node --purge --yes; then exit 1; fi
    test -f /var/lib/ocservia-vpn-audit/events.sqlite
    python3 /uninstall-node --purge --yes --accept-audit-loss
    python3 /uninstall-node --purge --yes
    test ! -d /var/lib/ocservia-agent
    test ! -d /etc/ocservia-agent
    if getent passwd ocserv-agent; then exit 1; fi
    test "$(cat /etc/ocserv/sentinel)" = preserved
    test "$(cat /run/ocserv-platform/foreign-socket-owner)" = shared
    install_package
    if [[ $FAMILY == deb ]]; then
      # Exercise both installed -> purge and remove -> purge with no uploader.
      lock_inode="$(stat -c %i /run/ocservia-agent-lifecycle.lock)"
      mkdir -p /var/log/journal
      echo shared >/var/log/journal/lifecycle-sentinel
      for mode in --purge --remove; do
        dpkg "$mode" ocservia-agent
        if [[ $mode == --remove ]]; then
          test -d /etc/ocservia-agent
          test ! -e /usr/sbin/ocservia-agent-uninstall
          dpkg --purge ocservia-agent
        fi
        for path in /etc/ocservia-agent /var/lib/ocservia-agent /var/lib/ocservia-privd \
          /var/lib/ocservia-upgrade /var/lib/ocservia-bootstrap /var/lib/ocservia-vpn-audit \
          /var/cache/ocservia-agent /var/cache/ocservia-upgrade; do
          test ! -e "$path"
        done
        if getent passwd ocserv-agent; then exit 1; fi
        if getent group ocserv-agent; then exit 1; fi
        test "$(stat -c %i /run/ocservia-agent-lifecycle.lock)" = "$lock_inode"
        test "$(cat /var/log/journal/lifecycle-sentinel)" = shared
        test "$(cat /etc/ocserv/sentinel)" = preserved
        test "$(cat /run/ocserv-platform/foreign-socket-owner)" = shared
        install_package
      done
      rm /var/log/journal/lifecycle-sentinel
    fi
    ;;
  *) exit 2 ;;
esac
