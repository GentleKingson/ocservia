#!/usr/bin/env bash

host_architecture() {
  local machine
  machine="$(uname -m)" || return
  case "${machine}" in
    x86_64) echo amd64 ;;
    aarch64) echo arm64 ;;
    *) echo "unsupported host architecture: ${machine} (expected x86_64 or aarch64)" >&2; return 1 ;;
  esac
}

host_os_release() (
  unset ID VERSION_ID VERSION_CODENAME UBUNTU_CODENAME
  # os-release is host metadata, distinct from the operator install.env data file.
  # shellcheck disable=SC1090
  . "$1" || return
  local codename="${VERSION_CODENAME:-}"
  [[ "${ID:-}" != ubuntu ]] || codename="${UBUNTU_CODENAME:-${codename}}"
  printf '%s:%s:%s\n' "${ID:-}" "${VERSION_ID:-}" "${codename}"
)
