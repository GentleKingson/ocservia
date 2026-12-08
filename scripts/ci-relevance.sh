#!/usr/bin/env bash
set -euo pipefail

if (($# != 5)); then
  echo "usage: $0 <event-name> <base-sha> <candidate-sha> <github-output> <quick|full>" >&2
  exit 2
fi
event="$1"; base_sha="$2"; candidate_sha="$3"; output="$4"; profile="$5"
case "${profile}" in quick|full) ;; *) echo 'CI profile must be quick or full' >&2; exit 2 ;; esac

declare -A selected=([go]=false [rust]=false [web]=false [database]=false [contracts]=false)

# Source style, docs, policy and hygiene always run. Scope the heavier jobs
# only when the changed paths have known owners; shared inputs fall through.
if [[ "${profile}" == quick && "${event}" =~ ^(pull_request|push)$ &&
  "${base_sha}" =~ ^[0-9a-f]{40}$ && "${candidate_sha}" =~ ^[0-9a-f]{40}$ ]]; then
  diff_file="$(mktemp)"
  trap 'rm -f -- "${diff_file}"' EXIT
  if git diff --name-only -z --no-renames "${base_sha}..${candidate_sha}" >"${diff_file}" && [[ -s "${diff_file}" ]]; then
    narrowed=true
    while IFS= read -r -d '' path; do
      case "${path}" in
        */Dockerfile|*.Dockerfile) narrowed=false; break ;;
        proto/*|testdata/*) selected[go]=true; selected[rust]=true; selected[contracts]=true ;;
        openapi/*) selected[go]=true; selected[web]=true; selected[contracts]=true ;;
        control-plane/gen/*) selected[go]=true; selected[database]=true; selected[contracts]=true ;;
        rust/crates/contracts/src/generated/*) selected[rust]=true; selected[contracts]=true ;;
        web/src/api/generated/*|web/package*.json|web/.prettierignore)
          selected[web]=true; selected[contracts]=true ;;
        control-plane/*|go.work|go.work.sum) selected[go]=true; selected[database]=true ;;
        signer/*) selected[go]=true ;;
        rust/*) selected[rust]=true ;;
        web/*) selected[web]=true ;;
        docs/*.md|README.md|CHANGELOG.md|SECURITY.md) ;;
        *) narrowed=false; break ;;
      esac
    done <"${diff_file}"
  fi
fi

for group in "${!selected[@]}"; do
  [[ "${narrowed:-false}" == true ]] || selected[$group]=true
  printf 'run_%s=%s\n' "${group}" "${selected[$group]}"
done >>"${output}"
