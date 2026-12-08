#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=deploy/lib/controller-runtime.sh
source "${ROOT}/deploy/lib/controller-runtime.sh"
COMPOSE_LAUNCHER="${OCSERV_CONTROLLER_COMPOSE_SH:-${ROOT}/deploy/production/compose.sh}"
PUBLIC_URL="${OCSERV_CONTROLLER_PUBLIC_URL:-}"

usage() {
  echo "usage: $0 --release-file /path/controller-release.json [--skip-backup]" >&2
  exit 2
}

fail() {
  echo "controller release smoke: $1" >&2
  exit 1
}

if (( $# < 2 || $# > 3 )) || [[ "$1" != "--release-file" ]] ||
  [[ $# == 3 && "$3" != "--skip-backup" ]]; then
  usage
fi

RELEASE_FILE="$2"
[[ "${RELEASE_FILE}" == /* && -f "${RELEASE_FILE}" && ! -L "${RELEASE_FILE}" ]] ||
  fail "release file must be an existing regular file"
[[ "$(realpath "${RELEASE_FILE}")" == "${RELEASE_FILE}" ]] ||
  fail "release file must be a canonical path without symlink ancestry"

command -v jq >/dev/null 2>&1 || fail "jq is required"
command -v curl >/dev/null 2>&1 || fail "curl is required"
[[ -x "${COMPOSE_LAUNCHER}" && ! -L "${COMPOSE_LAUNCHER}" ]] ||
  fail "production Compose launcher is missing or not executable"
[[ "${COMPOSE_LAUNCHER}" == /* && "$(realpath "${COMPOSE_LAUNCHER}")" == "${COMPOSE_LAUNCHER}" ]] ||
  fail "production Compose launcher must be a canonical path"

runtime_validate_manifest "release file" "${RELEASE_FILE}"
expected_version="$(jq -er '.release_version' "${RELEASE_FILE}")"
expected_commit="$(jq -er '.source_commit' "${RELEASE_FILE}")"
runtime_export_images "${RELEASE_FILE}"

if [[ -z "${PUBLIC_URL}" ]]; then
  [[ -n "${OCSERV_PUBLIC_HOST:-}" ]] || fail "OCSERV_PUBLIC_HOST or OCSERV_CONTROLLER_PUBLIC_URL is required"
  PUBLIC_URL="https://${OCSERV_PUBLIC_HOST}"
fi
PUBLIC_URL="${PUBLIC_URL%/}"
[[ "${PUBLIC_URL}" =~ ^https://[^[:space:]]+$ ]] ||
  fail "public Controller URL must use HTTPS"

services=(control-plane transportd)
if [[ "${OCSERV_DATABASE_DEPLOYMENT:-bundled}" == bundled ]]; then
  services=(postgres "${services[@]}")
fi
if [[ "${3:-}" != --skip-backup ]]; then
  services+=(backup)
fi
if [[ "${OCSERV_DEPLOYMENT_MODE:-standalone}" == integrated ]]; then
  relay=relay
  [[ "${OCSERV_TLS_MODE:-manual}" != acme ]] || relay="relay-acme"
  services+=("${relay}" signer)
fi
health_json="$("${COMPOSE_LAUNCHER}" ps --format json "${services[@]}")" ||
  fail "cannot inspect Compose health"
required_json="$(printf '%s\n' "${services[@]}" | jq -R . | jq -s .)"
jq -s -e --argjson required "${required_json}" '
  if type != "array" then false
  else
    . as $services |
    $required | all(.[];
      . as $service |
      any($services[]; .Service == $service and .State == "running" and .Health == "healthy"))
  end
' <<<"${health_json}" >/dev/null || fail "required Compose services are not healthy"

request_json() {
  local path="$1"
  curl --fail --silent --show-error --proto '=https' --tlsv1.2 \
    --connect-timeout 5 --max-time 15 "${PUBLIC_URL}${path}"
}

# Caddy can become healthy before its first ACME certificate is ready. Retry
# handshake failures only; certificate trust and response checks stay strict.
for attempt in {1..30}; do
  if ready_json="$(request_json /api/v1/readyz)"; then
    break
  else
    status=$?
  fi
  [[ "${OCSERV_TLS_MODE:-manual}" == acme && "${status}" == 35 && "${attempt}" != 30 ]] ||
    fail "public Controller readiness probe failed"
  sleep 2
done
jq -e 'type == "object" and .status == "ok"' <<<"${ready_json}" >/dev/null ||
  fail "public Controller readiness response is invalid"

version_json="$(request_json /api/v1/version)" || fail "public Controller version probe failed"
jq -e --arg expected_version "${expected_version}" --arg expected_commit "${expected_commit}" '
  type == "object" and
  .version == $expected_version and
  .commit == $expected_commit
' <<<"${version_json}" >/dev/null ||
  fail "running Controller identity does not match the target release"

echo "Controller release smoke passed (${expected_version})"
