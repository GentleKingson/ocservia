#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"
scope="${1-all}"
case "${scope}:$#" in
  all:0|all:1|source-style:1|contracts:1) ;;
  *) echo "usage: $0 [all|source-style|contracts]" >&2; exit 2 ;;
esac
cd "${ROOT}"
if [[ "${scope}" != contracts ]]; then
  if git grep -I -n $'\r' -- '*.yaml' '*.yml' '*.proto' '*.go' '*.rs' '*.ts'; then
    echo "CRLF line ending found" >&2
    exit 1
  fi
  shell_sources=()
  python_sources=()
  while IFS= read -r -d '' path; do
    [[ -f "${path}" ]] || continue
    IFS= read -r shebang <"${path}" || true
    if [[ "${shebang}" =~ ^\#!.*(/|[[:space:]])(ba)?sh([[:space:]]|$) ]]; then
      shell_sources+=("${path}")
    fi
    [[ "${path}" != *.py ]] || python_sources+=("${path}")
  done < <(git ls-files -z -- scripts deploy .agents)
  shellcheck -x "${shell_sources[@]}"
  # E225,E226,E231,E302,E303,E305,E306 spacing rules require preview mode in the pinned Ruff release.
  ruff check --preview --select E4,E7,E9,F,E225,E226,E231,E302,E303,E305,E306 -- "${python_sources[@]}"
  actionlint -pyflakes=''
fi
if [[ "${scope}" != source-style ]]; then
  (cd "${ROOT}/proto" && buf format --diff --exit-code && buf lint)
  (cd "${ROOT}/web" && npx --no-install redocly lint \
    --config ../openapi/.redocly.yaml ../openapi/openapi.yaml)
fi
