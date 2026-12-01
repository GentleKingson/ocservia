#!/usr/bin/env bash
# Native package lifecycle, in a disposable container; no host service changes.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
package="$(realpath "${1:?usage: agent-package-lifecycle-smoke.sh PACKAGE.deb|PACKAGE.rpm}")"
case "$package" in
  *.deb) image="${AGENT_LIFECYCLE_IMAGE:-ubuntu:24.04}" ;;
  *.rpm) image="${AGENT_LIFECYCLE_IMAGE:-rockylinux:9}" ;;
  *) exit 2 ;;
esac
docker run --rm -i -v "$package:/package:ro" \
  -v "$ROOT/deploy/managed-node/uninstall.py:/uninstall-node:ro" \
  "$image" bash -s -- "${package##*.}" <<'SMOKE'
set -euo pipefail
family="$1"
if [[ "$family" == deb ]]; then
  if ! command -v python3 >/dev/null; then
    apt-get update -qq
    apt-get install -y -qq python3 systemd curl openssl util-linux diffutils ca-certificates
  fi
  install_package() { dpkg -i /package; }
else
  dnf install -y -q --allowerasing python3 systemd curl openssl util-linux diffutils ca-certificates
  install_package() { rpm -U --replacepkgs /package; }
fi
install_package
mkdir -p /root/archives /etc/ocserv /run/ocserv-platform
printf 'shared configuration\n' >/etc/ocserv/sentinel
printf 'shared socket sentinel\n' >/run/ocserv-platform/shared
controller=$(printf 'a%.0s' {1..64})
identity() { runuser -u ocserv-agent -- /usr/libexec/ocservia/ocservia-agent --prepare-enrollment --controller "$controller"; }
old=$(identity)
printf 'NODE_ID=01900000-0000-7000-8000-000000000001\n' >/etc/ocservia-agent/agent.env
printf 'journal evidence\n' >/var/lib/ocservia-agent/agent.db
# A configured hook must block Remove while package files and identity remain.
printf 'connect-script = /usr/libexec/ocservia/vpn-session-hook\n' >/etc/ocserv/ocserv.conf
if /usr/sbin/ocservia-agent-uninstall --remove --yes; then exit 1; fi
rm /etc/ocserv/ocserv.conf
printf 'Remove\nREMOVE\n' | script -qec /usr/sbin/ocservia-agent-uninstall /dev/null
test ! -e /usr/sbin/ocservia-agent-uninstall
test -f /var/lib/ocservia-agent/agent.db
install_package
test "$(identity)" = "$old"
# One local TLS API fixture verifies the CLI's existing revocation contract.
# It deliberately returns committed-but-pending first; it is not a Controller.
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
  -addext subjectAltName=DNS:localhost -keyout /root/key.pem -out /root/ca.pem 2>/dev/null
printf '__Host-ocservia_session=smoke\n' >/root/cookie
chmod 0600 /root/cookie
cat >/root/controller.py <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import ssl

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        assert self.path == '/api/v1/nodes/01900000-0000-7000-8000-000000000001/revocation'
        assert self.headers['Cookie'] == '__Host-ocservia_session=smoke'
        assert self.headers['Origin'] == 'https://localhost:9443'
        assert self.headers['X-Workspace-ID'] == '01900000-0000-7000-8000-000000000002'
        assert json.loads(self.rfile.read(int(self.headers['Content-Length'])))['reason']
        marker = Path('/root/revoked')
        self.send_response(200 if marker.exists() else 503)
        self.end_headers()
        marker.touch()
        self.wfile.write(json.dumps({'id': '01900000-0000-7000-8000-000000000001', 'status': 'revoked'}).encode())

server = HTTPServer(('localhost', 9443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain('/root/ca.pem', '/root/key.pem')
server.socket = context.wrap_socket(server.socket, server_side=True)
print('ready', flush=True)
server.serve_forever()
PY
coproc API { exec python3 /root/controller.py; }
api_pid=$API_PID
trap 'kill "$api_pid" 2>/dev/null || true' EXIT
read -r -t 30 ready <&"${API[0]}"
[[ "$ready" == ready ]]
export SSL_CERT_FILE=/root/ca.pem
export NO_PROXY=localhost,127.0.0.1
purge=(python3 /uninstall-node --purge --yes --controller https://localhost:9443
  --workspace 01900000-0000-7000-8000-000000000002 --cookie-file /root/cookie
  --archive /root/archives/audit.tar.gz)
if "${purge[@]}"; then exit 1; fi
test -f /var/lib/ocservia-agent/agent.db
test ! -e /root/archives/audit.tar.gz
# Remove -> Purge must work without the installed CLI. A TLS alias blocks it.
/usr/sbin/ocservia-agent-uninstall --remove --yes
printf 'certificate\n' >/etc/ocservia-agent/server.pem
ln -s /etc/ocservia-agent/server.pem /etc/ocserv/server.pem
if "${purge[@]}"; then exit 1; fi
rm /etc/ocserv/server.pem
# An unresolved upgrade also blocks deletion; preserve its evidence on retry.
mkdir -p /var/lib/ocservia-upgrade/operations/01900000-0000-7000-8000-000000000003
printf 'running\n' >/var/lib/ocservia-upgrade/operations/01900000-0000-7000-8000-000000000003/state
if "${purge[@]}"; then exit 1; fi
printf 'failed\n' >/var/lib/ocservia-upgrade/operations/01900000-0000-7000-8000-000000000003/state
# A shared group must fail safely after archiving; retry keeps both snapshots.
useradd -M -G ocserv-agent audit-observer
if "${purge[@]}"; then exit 1; fi
test -f /var/lib/ocservia-agent-retirement.json
test -f /root/archives/audit.tar.gz
gpasswd -d audit-observer ocserv-agent
"${purge[@]}"
"${purge[@]}"
test ! -d /var/lib/ocservia-agent
test ! -d /var/lib/ocservia-upgrade
test ! -d /etc/ocservia-agent
! getent passwd ocserv-agent
tar -xOf /root/archives/audit.tar.gz var/lib/ocservia-agent/agent.db | grep -Fx 'journal evidence'
! tar -tf /root/archives/audit.tar.gz | grep -E '/identity/|\.key$|\.pem$'
test "$(cat /etc/ocserv/sentinel)" = 'shared configuration'
test "$(cat /run/ocserv-platform/shared)" = 'shared socket sentinel'
install_package
new=$(identity)
test "$new" != "$old"
echo 'Native package Remove / Purge / new enrollment identity PASS'
SMOKE
