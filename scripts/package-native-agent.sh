#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
# shellcheck disable=SC1091
source "${ROOT}/scripts/env.sh"

OUTPUT_DIR="${OUTPUT_DIR:?OUTPUT_DIR is required}"
VERSION="${VERSION:?VERSION is required}"
SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:?SOURCE_DATE_EPOCH is required}"
PACKAGE_ARCH="${PACKAGE_ARCH:?PACKAGE_ARCH is required}"

if [[ ! "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc[.][1-9][0-9]*)?$ ]] || ! [[ "${SOURCE_DATE_EPOCH}" =~ ^[0-9]+$ ]]; then
  echo "VERSION must be SemVer and SOURCE_DATE_EPOCH must be numeric" >&2
  exit 2
fi
case "${PACKAGE_ARCH}" in
  amd64 | arm64) ;;
  *)
    echo "PACKAGE_ARCH must be amd64 or arm64" >&2
    exit 2
    ;;
esac
case "${PACKAGE_ARCH}" in
  amd64) rpm_arch=x86_64 ;;
  arm64) rpm_arch=aarch64 ;;
esac
if ! command -v nfpm >/dev/null 2>&1; then
  echo "nfpm is required on PATH (scripts/bootstrap.sh native-packages)" >&2
  exit 1
fi

mkdir -p -- "${OUTPUT_DIR}"
OUTPUT_DIR="$(cd "${OUTPUT_DIR}" && pwd)"
work="$(mktemp -d)"
config="${work}/nfpm.yaml"
trap 'rm -rf -- "${work}"' EXIT
{
  echo '#!/bin/sh'
  echo 'set -eu'
  cat "${ROOT}/deploy/lib/node-install-guard.sh"
  cat <<'PREINSTALL'
if [ "${OCSERVIA_LIFECYCLE_CHILD:-}" != 1 ]; then
  umask 077
  exec 9>>/run/ocservia-agent-lifecycle.lock
  flock -n 9 || { echo 'Agent lifecycle operation in progress' >&2; exit 1; }
fi
node_install_guard "${OCSERVIA_LIFECYCLE_CHILD:-0}"
PREINSTALL
} >"${work}/preinstall.sh"
# dpkg --configure can resume independently of preinst after a failed unpack.
cat "${work}/preinstall.sh" "${ROOT}/deploy/package/postinstall.sh" >"${work}/postinstall.sh"
# Keep cleanup in dpkg's retained postrm, not in a package-owned executable.
sed -e "/^@UNINSTALL@\$/r ${ROOT}/deploy/managed-node/uninstall.py" \
  -e '/^@UNINSTALL@$/d' "${ROOT}/deploy/package/postremove.sh" >"${work}/postremove.sh"
chmod 0755 "${work}/preinstall.sh" "${work}/postinstall.sh" "${work}/postremove.sh"
sed -e "s/@VERSION@/${VERSION}/g" -e "s/@ARCH@/${PACKAGE_ARCH}/g" \
  -e "s|@PREINSTALL@|${work}/preinstall.sh|g" -e "s|@POSTINSTALL@|${work}/postinstall.sh|g" \
  -e "s|@POSTREMOVE@|${work}/postremove.sh|g" \
  "${ROOT}/deploy/package/nfpm.yaml" >"${config}"
cd "${ROOT}"
for binary in ocservia-agent ocservia-privd ocservia-upgrader; do
  [[ "$(rust/target/release/"${binary}" --version)" == "${binary} ${VERSION}" ]]
done
deb="${OUTPUT_DIR}/ocservia-agent_${VERSION}-1_${PACKAGE_ARCH}.deb"
rpm="${OUTPUT_DIR}/ocservia-agent-${VERSION}-1.${rpm_arch}.rpm"
nfpm package --config "${config}" --packager deb --target "${deb}"
nfpm package --config "${config}" --packager rpm --target "${rpm}"
test -s "${deb}" && test -s "${rpm}"
printf '%s\n%s\n' "${deb}" "${rpm}"
