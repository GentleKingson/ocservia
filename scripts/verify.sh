#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT}"
make docs-check policy-check hygiene-check
scripts/lint.sh source-style
CONTRACT_BASE_REF="${CONTRACT_BASE_REF:-origin/main}" bash scripts/ci-tools-check.sh
scripts/go-check.sh full
scripts/rust-check.sh
scripts/transport-boundary-check.sh
scripts/agent-boundary-check.sh --rust-only
scripts/web-check.sh basic
scripts/database-postgres-smoke.sh
