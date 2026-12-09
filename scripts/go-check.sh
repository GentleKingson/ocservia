#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"

MODE="${1:-full}"
MODULE="${2:-all}"
if (($# > 2)); then
  echo "usage: $0 [full|standard|race] [all|control-plane|signer]" >&2
  exit 2
fi
case "${MODE}" in
  full | standard | race) ;;
  *)
    echo "unsupported Go check mode: ${MODE}" >&2
    exit 2
    ;;
esac
case "${MODULE}" in
  all) GO_MODULES=(control-plane signer) ;;
  control-plane|signer) GO_MODULES=("${MODULE}") ;;
  *) echo "unsupported Go module: ${MODULE}" >&2; exit 2 ;;
esac

# shellcheck source=scripts/go-test-environment.sh
source "${ROOT}/scripts/go-test-environment.sh"
require_test_commands go
if [[ "${MODE}" != race ]]; then
  require_test_commands gofmt
fi
if [[ "${MODE}" != standard ]]; then
  require_go_race
fi

if [[ "${MODE}" != "race" ]]; then
  test -z "$(gofmt -l "${GO_MODULES[@]/#/${ROOT}/}")"
  for module in "${GO_MODULES[@]}"; do
    (cd "${ROOT}/${module}" && go vet ./...)
  done
fi

test_flags=(-count=1)
# The explicit go vet above covers the subset that go test would repeat.
[[ "${MODE}" == race ]] || test_flags+=(-vet=off)
[[ "${MODE}" == standard ]] || test_flags+=(-race)
"${ROOT}/scripts/test.sh" go --module "${MODULE}" "${test_flags[@]}"
