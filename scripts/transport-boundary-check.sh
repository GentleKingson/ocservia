#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"

mode="${1-all}"
case "${mode}" in
  all|--go-only|--rust-only) ;;
  *) echo "usage: $0 [all|--go-only|--rust-only]" >&2; exit 2 ;;
esac

if [[ "${mode}" == all || "${mode}" == --go-only ]]; then
  for module in control-plane signer; do
    # Finish loading the graph before grep can stop reading on its first match.
    go_deps="$(cd "${ROOT}/${module}" && go list -deps ./...)" || exit "$?"
    if grep -Eiq '(^|/)iroh($|/)' <<<"${go_deps}"; then
      echo "Go dependency graph (${module}) must not contain Iroh" >&2
      exit 1
    else
      status=$?
      [[ "${status}" == 1 ]] || exit "${status}"
    fi
  done
fi

if [[ "${mode}" == all || "${mode}" == --rust-only ]]; then
  transport_tree="$(cd "${ROOT}/rust" && cargo tree --locked --package ocservia-transportd --prefix none)"
  if grep -Eiq '^(postgres|postgres-types|tokio-postgres|sqlx|diesel|sea-orm|rusqlite) ' <<<"${transport_tree}"; then
    echo "transportd dependency graph must not contain a database client" >&2
    exit 1
  fi

  if grep -R --line-number --include='*.rs' -E '(postgres://|postgresql://|DATABASE_URL)' \
    "${ROOT}/rust/crates/transportd"; then
    echo "transportd source must not contain database configuration" >&2
    exit 1
  fi
fi
