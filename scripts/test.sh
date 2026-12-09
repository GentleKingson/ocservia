#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"
scope="${1:-all}"
(($# == 0)) || shift
case "${scope}:$#" in
  all:0|rust:0|web:0|go:*) ;;
  *) echo 'usage: test.sh [all|rust|web|go [--module all|control-plane|signer] [go-test-flags...]]' >&2; exit 2 ;;
esac
modules=(control-plane signer)
if [[ "${scope}" == go && "${1:-}" == --module ]]; then
  case "${2:-}" in
    all) ;;
    control-plane|signer) modules=("$2") ;;
    *) echo 'Go module must be all, control-plane or signer' >&2; exit 2 ;;
  esac
  shift 2
fi

if [[ "${scope}" == all || "${scope}" == go ]]; then
  # shellcheck source=scripts/go-test-environment.sh
  source "${ROOT}/scripts/go-test-environment.sh"
  GO_TEST_TMPDIR="$(private_go_tmpdir go-test-tmp)"
  trap 'rm -rf -- "${GO_TEST_TMPDIR}"' EXIT
  export TMPDIR="${GO_TEST_TMPDIR}"
  for module in "${modules[@]}"; do
    (cd "${ROOT}/${module}" && go test "$@" ./...)
  done
fi
if [[ "${scope}" == all || "${scope}" == rust ]]; then
  (cd "${ROOT}/rust" && cargo test --workspace --all-features --lib --bins)
fi
if [[ "${scope}" == all || "${scope}" == web ]]; then
  (cd "${ROOT}/web" && npm test)
fi
