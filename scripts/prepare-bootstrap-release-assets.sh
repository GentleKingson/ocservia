#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if (($# != 2)); then
  echo "usage: prepare-bootstrap-release-assets.sh <asset-dir> <release-tag>" >&2
  exit 2
fi

asset_dir="$(realpath -- "$1")"
release_tag="$2"
if [[ ! "${release_tag}" =~ ^v[0-9]+[.][0-9]+[.][0-9]+(-rc[.][1-9][0-9]*)?$ ]]; then
  echo "release tag must be vX.Y.Z or vX.Y.Z-rc.N: ${release_tag}" >&2
  exit 2
fi
[[ -d "${asset_dir}" ]] || {
  echo "bootstrap asset directory does not exist: ${asset_dir}" >&2
  exit 1
}

copy_asset() {
  local source="$1" name="$2"
  [[ -f "${source}" && ! -L "${source}" && -x "${source}" ]] || {
    echo "bootstrap source is missing, not executable, or a symlink: ${source}" >&2
    exit 1
  }
  if LC_ALL=C grep -q $'\r' "${source}"; then
    echo "bootstrap source must use LF line endings: ${source}" >&2
    exit 1
  fi
  install -m 0755 -- "${source}" "${asset_dir}/${name}"
}

copy_asset "${ROOT}/deploy/production/controller-bootstrap.sh" "install-controller"
copy_asset "${ROOT}/deploy/managed-node/install.sh" "install-node"
copy_asset "${ROOT}/deploy/managed-node/uninstall.py" "uninstall-node"

# Each installer is self-contained and pins the exact Release by default.
for asset in install-controller install-node; do
  python3 - "${asset_dir}/${asset}" "${ROOT}" "${release_tag}" <<'EMBED'
from pathlib import Path
import sys
p, root = Path(sys.argv[1]), Path(sys.argv[2])
s = p.read_text()
for helper in ('host-platform', 'install-env', 'controller-runtime', 'node-bootstrap', 'node-install-guard'):
    marker = f'source "${{SCRIPT_LIB}}/{helper}.sh" # release-embed'
    s = s.replace(marker, (root / f'deploy/lib/{helper}.sh').read_text())
if '# release-embed' in s:
    sys.exit(f'unexpanded release-embed marker in {p}')
marker = 'readonly DEFAULT_VERSION=""\n'
if s.splitlines().count(marker.rstrip('\n')) != 1:
    sys.exit(f'{p} must contain exactly one default version marker')
p.write_text(s.replace(marker, f'readonly DEFAULT_VERSION="{sys.argv[3]}"\n'))
EMBED
done
install -m 0644 "${ROOT}/install.env.example" "${asset_dir}/install.env.example"
runtime="$(mktemp -d)"
trap 'rm -rf -- "${runtime}"' EXIT
# Only runtime scripts, Compose files and bind-mounted public configuration.
files=(deploy/lib/host-platform.sh deploy/lib/install-env.sh deploy/lib/controller-runtime.sh deploy/lib/quick-materials.sh deploy/lib/postgres-entrypoint.sh)
for file in bootstrap-host.sh install.sh controller.sh compose.sh controller-release-smoke.sh rotate-postgres-credentials.sh; do
  files+=("deploy/production/${file}")
done
files+=(deploy/production/compose.yaml deploy/production/Caddyfile deploy/production/postgresql.conf deploy/production/otel-collector.yaml
  deploy/production/integrated/Caddyfile deploy/production/integrated/Caddyfile.acme
  deploy/production/integrated/site.caddy deploy/production/integrated/relay.caddy
  deploy/production/integrated/relay.acme.toml deploy/production/integrated/relay.shared-acme.toml
  deploy/production/relay/compose.sh deploy/production/relay/compose.yaml deploy/production/relay/relay.toml deploy/production/postgres-init/001-runtime-role.sh install.env.example)
for file in "${files[@]}"; do
  mkdir -p "${runtime}/$(dirname "${file}")"
  cp -p "${ROOT}/${file}" "${runtime}/${file}"
done
printf '%s %s\n' "${release_tag}" "$(git -C "${ROOT}" rev-parse HEAD)" >"${runtime}/RELEASE"
(cd "${runtime}" && find deploy install.env.example RELEASE -type f | LC_ALL=C sort | xargs sha256sum >SHA256SUMS)
archive="controller-runtime-${release_tag}.tar.gz"
(cd "${runtime}" && find deploy install.env.example RELEASE SHA256SUMS -type f | LC_ALL=C sort | tar -czf "${asset_dir}/${archive}" -T -)
(cd "${asset_dir}" && sha256sum "${archive}" >"${archive}.sha256")
