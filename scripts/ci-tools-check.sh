#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT}"
: "${CONTRACT_BASE_REF:?contract_base_ref is required for contract checks}"

if ! base_sha="$(git rev-parse --verify --end-of-options "${CONTRACT_BASE_REF}^{commit}")"; then
  git fetch --no-tags -- origin "${CONTRACT_BASE_REF}"
  base_sha="$(git rev-parse --verify 'FETCH_HEAD^{commit}')"
fi
case "${CONTRACT_EVENT:-}" in
  pull_request)
    base_sha="$(git merge-base "${base_sha}" "${CONTRACT_HEAD_SHA:?PR head is required}")"
    ;;
  workflow_dispatch)
    git merge-base --is-ancestor "${base_sha}" HEAD || {
      echo 'Manual contract baseline must be on the candidate history' >&2
      exit 1
    }
    ;;
esac

bash scripts/lint.sh contracts
bash scripts/check-breaking.sh "${base_sha}"
bash scripts/generated-clean.sh
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  printf 'contract_base_sha=%s\n' "${base_sha}" >>"${GITHUB_OUTPUT}"
fi
