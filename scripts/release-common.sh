#!/usr/bin/env bash
# Pinned third-party runtime images and Controller image loading for CI.

release_metadata="$(python3 "$(dirname "${BASH_SOURCE[0]}")/controller_release_manifest.py")" || return
{
  read -r -a RELEASE_CONTROLLER_ROLES
  read -r OCSERV_POSTGRES_IMAGE
  read -r OCSERV_OTEL_IMAGE
} <<<"${release_metadata}"
unset release_metadata
readonly RELEASE_CONTROLLER_ROLES OCSERV_POSTGRES_IMAGE OCSERV_OTEL_IMAGE
export OCSERV_POSTGRES_IMAGE OCSERV_OTEL_IMAGE

release_load_controller_images() {
  local images_dir="${1:?}" version="${2:?}" arch="${3:?}" image_prefix="${4:-ghcr.io/gentlekingson/ocservia}"
  local name source archive start_load_wait idx
  local -a pids=()
  local load_errors=0 max_load_jobs=4
  for idx in "${!RELEASE_CONTROLLER_ROLES[@]}"; do
    name="${RELEASE_CONTROLLER_ROLES[idx]}"
    archive="${images_dir}/${name}-linux-${arch}.tar"
    if [[ ! -s "${archive}" ]]; then
      echo "Controller image archive is missing or empty: ${archive}" >&2
      load_errors=1
      break
    fi
    docker load -i "${archive}" >/dev/null &
    pids+=("$!")
    if ((idx + 1 >= max_load_jobs)); then
      wait "${pids[idx + 1 - max_load_jobs]}" || load_errors=1
    fi
  done
  start_load_wait=$((${#pids[@]} >= max_load_jobs ? ${#pids[@]} - max_load_jobs + 1 : 0))
  for ((idx = start_load_wait; idx < ${#pids[@]}; idx++)); do
    wait "${pids[idx]}" || load_errors=1
  done
  ((load_errors == 0)) || return 1
  for name in "${RELEASE_CONTROLLER_ROLES[@]}"; do
    source="${image_prefix}/${name}:${version}-linux-${arch}"
    # Unrelated binfmt handlers could otherwise run a foreign image emulated.
    [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "${source}")" == "linux/${arch}" ]] || return 1
  done
}
