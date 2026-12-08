#!/usr/bin/env bash
# Pinned third-party runtime images and Controller image loading for CI.

readonly RELEASE_CONTROLLER_ROLES=(gateway control transport backup edge relay signer)
readonly OCSERV_POSTGRES_IMAGE="docker.io/library/postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
readonly OCSERV_OTEL_IMAGE="docker.io/otel/opentelemetry-collector@sha256:5dfb40297a8da893e4e9b6b98d3ddbdd9082f73611170d6381e355e08b235334"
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
