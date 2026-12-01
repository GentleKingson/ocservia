#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
source "${ROOT}/scripts/env.sh"
source "${ROOT}/scripts/go-test-environment.sh"
source "${ROOT}/scripts/release-common.sh"

require_test_commands go python3
require_test_docker

image="${OCSERV_POSTGRES_IMAGE}"
directory="${ROOT}/control-plane/migrations"
stray="$(find "${directory}" -maxdepth 1 -type f \( -name '*.sql' -o -name '*.json' \))"
[[ -z "${stray}" ]] || { echo "unexpected top-level migration artifacts in ${directory}: ${stray}" >&2; exit 1; }
[[ -f "${directory}/sql/0001_initial_schema.sql" ]] || { echo "missing baseline migration ${directory}/sql/0001_initial_schema.sql" >&2; exit 1; }
[[ ! -e "${ROOT}/control-plane/internal/database/mysql" ]] || { echo 'retired MySQL database package remains present' >&2; exit 1; }

postgres_wait_tcp() {
  local i
  # initdb's temporary server only listens on the Unix socket.
  for ((i = 0; i < 240; i++)); do
    if docker exec -e PGPASSWORD=test-owner-only "${name}" psql -X -h 127.0.0.1 \
      -U ocservia_owner -d ocservia -Atc 'SELECT 1' >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.25
  done
  return 1
}

tmp="$(private_go_tmpdir pg-smoke)"
name="ocservia-pg-smoke-$$"
cleanup() {
  local status=$?
  trap - EXIT INT TERM
  docker rm -fv "${name}" >/dev/null 2>&1 || true
  rm -rf -- "${tmp}"
  exit "${status}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export TMPDIR="${tmp}"
port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
docker run -d --name "${name}" -p "127.0.0.1:${port}:5432" \
  -e POSTGRES_DB=ocservia -e POSTGRES_USER=ocservia_owner \
  -e POSTGRES_PASSWORD=test-owner-only "${image}" >/dev/null

postgres_wait_tcp || { echo 'PostgreSQL did not become ready' >&2; exit 1; }
docker exec "${name}" psql -v ON_ERROR_STOP=1 -U ocservia_owner -d ocservia \
  -c "CREATE ROLE ocservia_app LOGIN PASSWORD 'test-runtime-only'" >/dev/null
docker exec "${name}" psql -v ON_ERROR_STOP=1 -U ocservia_owner -d postgres \
  -c 'CREATE DATABASE initialization_smoke' >/dev/null

port="$(docker port "${name}" 5432/tcp | sed 's/127.0.0.1://')"
export OCSERV_TEST_OWNER_DATABASE_URL="postgres://ocservia_owner:test-owner-only@127.0.0.1:${port}/ocservia?sslmode=disable"
export OCSERV_TEST_DATABASE_URL="postgres://ocservia_app:test-runtime-only@127.0.0.1:${port}/ocservia?sslmode=disable"
export OCSERV_TEST_INITIALIZATION_DATABASE_URL="postgres://ocservia_owner:test-owner-only@127.0.0.1:${port}/initialization_smoke?sslmode=disable&pool_max_conns=1"

if [[ -n ${OCSERV_TEST_NATIVE_CONTAINER:-} ]]; then
  (cd "${ROOT}/control-plane" && go test -tags integration -count=1 ./internal/enrollment -run '^TestEnrollmentBackendIntegration$')
  exit
fi

(cd "${ROOT}/control-plane" && go test -tags=integration -count=1 -p 1 \
  ./migrations ./internal/database/connection ./internal/platform/app \
  -run '^(TestDatabaseInitializationSmoke|TestControllerLockSessionLoss|TestDatabaseCoreSmoke)$')
