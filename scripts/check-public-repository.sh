#!/usr/bin/env bash
set -euo pipefail

ROOT="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"

forbidden_path='(^|/)(AGENTS\.override\.md|\.ocservia-control)(/|$)|(^|/)(implementation-tracker\.csv|EVIDENCE\.md)$|(^|/)(prompts?|threat-models?|internal-adrs?|localserver-logs?)(/|$)'
tracked="$(git -C "${ROOT}" ls-files)"

if printf '%s\n' "${tracked}" | grep -E "${forbidden_path}"; then
  echo "tracked paths contain local implementation-control material" >&2
  exit 1
fi

# Permit only the exact key-directory ignore rule, not other local-path disclosures.
if git -C "${ROOT}" grep -I -n -E '\.ocservia-control/|implementation-tracker\.csv' -- \
  ':!scripts/check-public-repository.sh' | \
  grep -v -E '^\.gitignore:[0-9]+:/\.ocservia-control/keys/$'; then
  echo "public files disclose local control paths" >&2
  exit 1
fi

# Hooks, helpers, environment, plugins and permission modes can run code or
# widen authority. New keys and allowed commands require explicit review.
settings="${ROOT}/.claude/settings.json"
if [[ -e "${settings}" ]] && ! jq -es '
  def string_list: type == "array" and all(.[]; type == "string");
  length == 1 and (.[0] | type == "object" and
    (keys - ["attribution", "autoCompactWindow", "effortLevel", "language", "model", "permissions"] == []) and
    all(.model, .effortLevel, .language; . == null or type == "string") and
    (.autoCompactWindow == null or (.autoCompactWindow | type == "number")) and
    (.attribution == null or (.attribution | type == "object" and
      (keys - ["commit", "pr", "sessionUrl"] == []) and
      all(.commit, .pr; . == null or type == "string") and
      (.sessionUrl == null or (.sessionUrl | type == "boolean")))) and
    (.permissions == null or (.permissions | type == "object" and
      (keys - ["allow", "ask", "deny"] == []) and all(.[]; string_list) and
      ((.allow // []) == []))))' "${settings}" >/dev/null; then
  echo "unaudited or invalid Claude Code settings: .claude/settings.json" >&2
  exit 1
fi

# Claude Code loads imports only outside code blocks.
[[ -s "${ROOT}/AGENTS.md" ]] || { echo "AGENTS.md is missing or empty" >&2; exit 1; }
if [[ -e "${ROOT}/CLAUDE.md" ]] && ! awk '/^[[:space:]]*(```|~~~)/ { fence = !fence; next }
  !fence && $0 == "@AGENTS.md" { found = 1 } END { exit !found }' "${ROOT}/CLAUDE.md"; then
  echo "CLAUDE.md must import AGENTS.md with an @AGENTS.md body line" >&2
  exit 1
fi
