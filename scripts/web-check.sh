#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"
mode="${1:-basic}"
case "${mode}" in basic|full) ;; *) echo 'usage: web-check.sh [basic|full]' >&2; exit 2 ;; esac
(cd "${ROOT}/web" && npm run format:check)
(cd "${ROOT}/web" && npm --ignore-scripts run lint)
cache_action=.github/actions/build-cache-credentials/index.js
(cd "${ROOT}" && web/node_modules/.bin/prettier --check "${cache_action}")
(cd "${ROOT}" && web/node_modules/.bin/eslint --config web/eslint.config.ts "${cache_action}")
(cd "${ROOT}/web" && npx --no-install vue-tsc --noEmit)
"${ROOT}/scripts/test.sh" web
(cd "${ROOT}/web" && npm run build)
if [[ "${mode}" == full ]]; then
  # Test the build above, not a separately managed server.
  (cd "${ROOT}/web" && unset PLAYWRIGHT_BASE_URL && npx --no-install playwright test --project=desktop)
fi
