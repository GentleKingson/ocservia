#!/usr/bin/env bash
# Path routing for Basic CI.
set -euo pipefail
# shellcheck source=scripts/release-common.sh
source "$(dirname "${BASH_SOURCE[0]}")/release-common.sh"

if (($# < 4 || $# > 5)); then
  echo "usage: $0 <event-name> <base-sha> <head-sha> <github-output> [quick|full]" >&2
  exit 2
fi

event="$1"; base_sha="$2"; head_sha="$3"; output="$4"
profile="${5-full}"
if [[ "${event}" != workflow_dispatch ]]; then profile=quick; fi
case "${profile}" in
  quick|full) ;;
  *) echo 'CI profile must be quick or full' >&2; exit 2 ;;
esac

flags=(run_go run_rust run_web run_database)
for flag in "${flags[@]}"; do printf -v "${flag}" false; done
reason=recognized_paths
changed=()
source_style=false
contracts=false
controller_cache_images=()

select_controller_images() {
  [[ "${event}" == push ]] || return 0
  local image
  for image in "$@"; do
    case " ${controller_cache_images[*]:-} " in *" ${image} "*) continue ;; esac
    controller_cache_images+=("${image}")
  done
}

fail_closed() {
  local flag
  reason="$1"
  for flag in "${flags[@]}"; do printf -v "${flag}" true; done
  source_style=true
  contracts=true
  select_controller_images "${RELEASE_CONTROLLER_ROLES[@]}"
}

# shellcheck disable=SC2034
classify_path() {
  local path="$1"
  case "${path}" in
    scripts/bootstrap.sh|scripts/env.sh|scripts/checksums.txt|toolchains.lock|.tool-versions|.github/actions/setup-tools/*|.github/workflows/ci.yml|scripts/ci-relevance.sh|scripts/test.sh|scripts/verify.sh|scripts/lint.sh|Makefile)
      fail_closed shared_ci_or_toolchain_changed ;;
    proto/*)
      run_go=true; run_rust=true; contracts=true ;;
    # The Controller has a route conformance test against the OpenAPI spec.
    openapi/*)
      run_go=true; run_web=true; contracts=true ;;
    control-plane/migrations/*|control-plane/internal/database/*|control-plane/internal/platform/app/*|control-plane/cmd/ocserv-control/*|control-plane/go.*|go.work*|scripts/database-postgres-smoke.sh|scripts/go-test-environment.sh|scripts/ci-go-cache-key.sh)
      run_go=true; run_database=true ;;
    deploy/production/compose.yaml|deploy/production/backup.Dockerfile|scripts/release-common.sh|scripts/controller_release_manifest.py)
      run_database=true ;;
    control-plane/gen/*)
      run_go=true; run_database=true; contracts=true ;;
    rust/crates/contracts/src/generated/*)
      run_rust=true; contracts=true ;;
    web/src/api/generated/*|web/package*.json|web/.prettierignore)
      run_web=true; contracts=true ;;
    control-plane/*|signer/*|scripts/go-check.sh)
      run_go=true ;;
    rust/*.Dockerfile|rust/deny.toml|web/*.Dockerfile|web/Dockerfile) ;;
    rust/*|scripts/rust-check.sh|scripts/agent-boundary-check.sh)
      run_rust=true ;;
    web/*|scripts/web-check.sh|.github/actions/build-cache-credentials/index.js|.nvmrc|.node-version)
      run_web=true ;;
    scripts/transport-boundary-check.sh)
      run_go=true; run_rust=true ;;
    scripts/generate.sh|scripts/generated-clean.sh|scripts/check-breaking.sh|scripts/ci-tools-check.sh)
      contracts=true ;;
    testdata/*)
      run_go=true; run_rust=true ;;
    scripts/*|deploy/*|.agents/*|.github/*|.dockerignore|.gitattributes|.gitignore|.claude/settings.json|*.md|docs/upstream/*|LICENSE|LICENSE.*) ;;
    *)
      fail_closed unknown_path ;;
  esac

  case "${path}" in
    scripts/*|deploy/*|.agents/*) source_style=true ;;
  esac

  # Warming is optional and only runs on main pushes. Match build-context
  # inputs, not the product suites (e.g. OpenAPI is not read by image builds).
  [[ "${event}" == push ]] || return 0
  case "${path}" in
    .dockerignore|scripts/build-release-controller.sh|scripts/buildx-cache.sh|scripts/release-common.sh|scripts/controller_release_manifest.py|.github/workflows/ci.yml|.github/actions/build-cache-credentials/*) select_controller_images "${RELEASE_CONTROLLER_ROLES[@]}" ;;
    toolchains.lock|scripts/checksums.txt) select_controller_images relay ;;
    control-plane/*_test.go|signer/*_test.go|web/e2e/*|web/test/*|web/playwright.*) ;;
    web/*|deploy/production/gateway.Dockerfile|deploy/production/Caddyfile) select_controller_images gateway ;;
    control-plane/*|THIRD_PARTY_NOTICES.md) select_controller_images control ;;
    signer/*|deploy/production/signer.Dockerfile) select_controller_images signer ;;
    rust/Cargo.*|rust/rust-toolchain.toml|rust/.cargo/*|rust/crates/*|rust/transportd.Dockerfile|deploy/production/transportd-relays.sh|deploy/prepare-transport-runtime.sh) select_controller_images transport ;;
    deploy/production/backup.Dockerfile|deploy/production/backup-entrypoint.sh|scripts/postgres-backup.sh) select_controller_images backup ;;
    deploy/production/edge.Dockerfile|deploy/production/integrated/nginx.conf.template|deploy/production/integrated/edge-entrypoint.sh) select_controller_images edge ;;
    deploy/production/relay.Dockerfile|deploy/production/relay.Cargo.lock|deploy/production/relay-entrypoint.sh|deploy/production/relay-healthcheck.sh|scripts/build-relay.sh) select_controller_images relay ;;
  esac
}

if [[ "${event}" == workflow_dispatch ]]; then
  fail_closed workflow_dispatch_basic_checks
elif [[ "${event}" != pull_request && "${event}" != push ]]; then
  fail_closed unsupported_event
elif ! [[ "${base_sha}" =~ ^[0-9a-f]{40}$ && "${head_sha}" =~ ^[0-9a-f]{40}$ ]]; then
  fail_closed invalid_sha
elif [[ "${event}" == push && "${base_sha}" == 0000000000000000000000000000000000000000 ]]; then
  fail_closed all_zero_before_sha
else
  diff_range="${base_sha}..${head_sha}"
  [[ "${event}" != pull_request ]] || diff_range="${base_sha}...${head_sha}"
  diff_file="$(mktemp)"
  trap 'rm -f -- "${diff_file}"' EXIT
  if ! git diff --name-only -z --no-renames "${diff_range}" >"${diff_file}"; then
    fail_closed invalid_diff
  elif [[ ! -s "${diff_file}" ]]; then
    fail_closed empty_diff_fail_closed
  else
    mapfile -d '' -t changed <"${diff_file}"
    for path in "${changed[@]}"; do classify_path "${path}"; done
  fi
fi

ci_suites=()
[[ "${source_style}" == false ]] || ci_suites+=(source-style)
[[ "${contracts}" == false ]] || ci_suites+=(contracts)
run_ci_tools=false
if ((${#ci_suites[@]})); then run_ci_tools=true; fi

{
  printf 'profile=%s\n' "${profile}"
  printf 'reason=%s\n' "${reason}"
  printf 'changed_count=%s\n' "${#changed[@]}"
  printf 'run_ci_tools=%s\n' "${run_ci_tools}"
  printf 'ci_suites=%s\n' "${ci_suites[*]}"
  printf 'controller_cache_images=%s\n' "${controller_cache_images[*]}"
  for flag in "${flags[@]}"; do printf '%s=%s\n' "${flag}" "${!flag}"; done
} >>"${output}"
