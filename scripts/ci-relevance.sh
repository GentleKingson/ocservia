#!/usr/bin/env bash
set -euo pipefail

if (($# != 5)); then
  echo "usage: $0 <event-name> <base-sha> <candidate-sha> <github-output> <quick|full>" >&2
  exit 2
fi
event="$1"; base_sha="$2"; candidate_sha="$3"; output="$4"; profile="$5"
case "${profile}" in quick|full) ;; *) echo 'CI profile must be quick or full' >&2; exit 2 ;; esac

declare -A selected=([go]=false [rust]=false [web]=false [database]=false [contracts]=false)
controller=false; signer=false

# Source style, docs, policy and hygiene always run. Scope the heavier jobs
# only when the changed paths have known owners; shared inputs fall through.
if [[ "${profile}" == quick && "${event}" =~ ^(pull_request|push)$ &&
  "${base_sha}" =~ ^[0-9a-f]{40}$ && "${candidate_sha}" =~ ^[0-9a-f]{40}$ ]]; then
  diff_file="$(mktemp)"
  trap 'rm -f -- "${diff_file}"' EXIT
  if git merge-base --is-ancestor "${base_sha}" "${candidate_sha}" &&
    git diff --name-status -z --no-renames "${base_sha}..${candidate_sha}" >"${diff_file}" && [[ -s "${diff_file}" ]]; then
    narrowed=true
    while IFS= read -r -d '' status; do
      # A rename includes a deletion with --no-renames. Keep removed owners and
      # malformed diffs on the conservative all-checks path.
      if ! IFS= read -r -d '' path || [[ "${status}" != A && "${status}" != M ]]; then
        narrowed=false; break
      fi
      case "${path}" in
        AGENTS.md|*/AGENTS.md|CLAUDE.md|*/CLAUDE.md|.claude/settings.json|.agents/setup|\
          docs/*.md|README.md|CHANGELOG.md|SECURITY.md|LICENSE|THIRD_PARTY_NOTICES.md|\
          .github/dependabot.yml|.github/CODEOWNERS|.github/PULL_REQUEST_TEMPLATE.md|.github/release.yml|\
          .gitattributes|.gitignore) ;;
        scripts/docs-check.sh|scripts/check-public-repository.sh|scripts/test-hygiene-check.sh|\
          scripts/format.sh|scripts/verify.sh) ;;
        # Release/runtime-only inputs have no Basic product-check consumer.
        .github/workflows/controller-cache.yml|.github/workflows/release.yml|.github/workflows/release-check.yml|\
          .github/workflows/release-agent.yml|.github/workflows/release-controller.yml|.github/workflows/security.yml|\
          .github/actions/download-release-product/*|.dockerignore|install.env.example|\
          scripts/build-agent-binaries.sh|scripts/build-relay.sh|scripts/build-release-controller.sh|\
          scripts/buildx-cache.sh|scripts/package-native-agent.sh|scripts/agent-package-lifecycle-smoke.sh|\
          scripts/check-agent-storage.sh|scripts/e2e.sh|scripts/export-node-sealing-keys.py|\
          scripts/postgres-backup.sh|scripts/prepare-bootstrap-release-assets.sh|scripts/publish-release.py|\
          scripts/release-controller-image-smoke.sh|scripts/release-product-identity.py|scripts/release_evidence.py|\
          scripts/scan-release-images.sh|scripts/strip-release-owner-attribution.py|\
          scripts/validate-release-packages.sh|scripts/verify-bootstrap-endpoint.sh|\
          control-plane/Dockerfile|rust/*.Dockerfile|web/Dockerfile|web/*.Dockerfile) ;;
        # Database initialization/permissions retain smoke coverage; the shared
        # release metadata supplies the pinned PostgreSQL image to that check.
        deploy/compose/postgres-init/*|deploy/production/postgres-init/*|\
          deploy/lib/postgres-entrypoint.sh|deploy/production/postgresql.conf|\
          scripts/database-postgres-smoke.sh|scripts/release-common.sh|scripts/controller_release_manifest.py)
          selected[database]=true ;;
        deploy/compose/*|deploy/lib/*|deploy/managed-node/*|deploy/package/*|\
          deploy/production/*|deploy/systemd/*|deploy/prepare-transport-runtime.sh) ;;
        .github/actions/build-cache-credentials/*|scripts/web-check.sh)
          selected[web]=true ;;
        scripts/go-check.sh) selected[go]=true ;;
        scripts/go-test-environment.sh|scripts/ci-go-cache-key.sh)
          selected[go]=true; selected[database]=true ;;
        scripts/rust-check.sh|scripts/agent-boundary-check.sh) selected[rust]=true ;;
        scripts/transport-boundary-check.sh) selected[go]=true; selected[rust]=true ;;
        scripts/test.sh) selected[go]=true; selected[rust]=true; selected[web]=true ;;
        scripts/generate.sh|scripts/generated-clean.sh|scripts/check-breaking.sh|scripts/ci-tools-check.sh|scripts/lint.sh)
          controller=true; selected[rust]=true; selected[web]=true; selected[contracts]=true ;;
        proto/*|testdata/*) controller=true; selected[rust]=true; selected[contracts]=true ;;
        openapi/*) controller=true; selected[web]=true; selected[contracts]=true ;;
        control-plane/gen/*) controller=true; selected[contracts]=true ;;
        rust/crates/contracts/src/generated/*) selected[rust]=true; selected[contracts]=true ;;
        web/src/api/generated/*|web/package*.json|web/.prettierignore|.node-version|.nvmrc)
          selected[web]=true; selected[contracts]=true ;;
        # Go workspace MVS can change either module's dependency resolution.
        go.work|go.work.sum|control-plane/go.mod|control-plane/go.sum|signer/go.mod|signer/go.sum)
          selected[go]=true; selected[database]=true ;;
        # Response serialization has no persistence, permission or assembly role.
        control-plane/internal/api/response.go)
          controller=true ;;
        control-plane/*) controller=true; selected[database]=true ;;
        signer/*) signer=true ;;
        rust/*) selected[rust]=true ;;
        web/*) selected[web]=true ;;
        # Global toolchains, bootstrap, routing/workflow orchestration and any
        # unrecognised path deliberately retain the all-checks fallback.
        *) narrowed=false; break ;;
      esac
    done <"${diff_file}"
  fi
fi

# Contract regeneration reaches Controller assembly and persistence. Database
# smoke also compiles/tests Controller, even when selected by a shared input.
if [[ "${selected[contracts]}" == true ]]; then selected[database]=true; fi
if [[ "${selected[database]}" == true ]]; then controller=true; fi

go_module=all
if [[ "${narrowed:-false}" == true && "${selected[go]}" == false ]]; then
  if [[ "${controller}" == true && "${signer}" == false ]]; then go_module=control-plane; fi
  if [[ "${signer}" == true && "${controller}" == false ]]; then go_module=signer; fi
  if [[ "${controller}" == true || "${signer}" == true ]]; then selected[go]=true; fi
fi
printf 'go_module=%s\n' "${go_module}" >>"${output}"

for group in "${!selected[@]}"; do
  [[ "${narrowed:-false}" == true ]] || selected[$group]=true
  printf 'run_%s=%s\n' "${group}" "${selected[$group]}"
done >>"${output}"
