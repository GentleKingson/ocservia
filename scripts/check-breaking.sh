#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"

if (($# > 2)) || [[ $# -eq 2 && "$2" != --baseline-only ]]; then
  echo "usage: $0 [base-ref] [--baseline-only]" >&2
  exit 2
fi
base_ref="${1:-origin/main}"
if ! base_sha="$(git -C "${ROOT}" rev-parse --verify --end-of-options "${base_ref}^{commit}" 2>/dev/null)"; then
  echo "contract comparison baseline is not a commit: ${base_ref}" >&2
  exit 1
fi
if [[ "${base_sha}" == "$(git -C "${ROOT}" rev-parse HEAD)" ]]; then
  echo "contract comparison baseline must differ from the candidate" >&2
  exit 1
fi
temporary="$(mktemp -d)"
trap 'rm -rf "${temporary}"' EXIT INT TERM
cd "${ROOT}"
mkdir -p "${temporary}/baseline"
git archive "${base_sha}" proto | tar -x -C "${temporary}/baseline"
test -f "${temporary}/baseline/proto/buf.yaml"

spec=openapi/openapi.yaml
git show "${base_sha}:${spec}" >"${temporary}/baseline.yaml"
[[ "${2:-}" != --baseline-only ]] || exit 0
buf breaking proto --against "${temporary}/baseline/proto"

# Apply the one-time HTTP retirement list only to the reviewed history, not
# the working spec. An earlier tag may carry the identical reviewed spec.
approved_before=276a5e87163b782eecd13f8d65105bac8297dab9
approved_after=3059e6e4d7077d6c7b113f3980687b3aeb88349b
if [[ "${base_sha}" != "${approved_after}" ]] &&
  git merge-base --is-ancestor "${base_sha}" "${approved_after}" &&
  git merge-base --is-ancestor "${approved_after}" HEAD &&
  { git merge-base --is-ancestor "${approved_before}" "${base_sha}" ||
    [[ "$(git rev-parse "${base_sha}:${spec}")" == "$(git rev-parse "${approved_before}:${spec}")" ]]; }; then
  git show "${approved_after}:${spec}" >"${temporary}/approved.yaml"
  echo "Checking approved HTTP transition from ${base_sha} to ${approved_after}"
  oasdiff breaking --fail-on ERR --err-ignore openapi/approved-retirements.txt \
    "${temporary}/baseline.yaml" "${temporary}/approved.yaml"
  mv "${temporary}/approved.yaml" "${temporary}/baseline.yaml"
fi
oasdiff breaking --fail-on ERR "${temporary}/baseline.yaml" "${spec}"
