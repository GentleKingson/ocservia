#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/env.sh
source "${ROOT}/scripts/env.sh"

mode="${1:-all}"
case "${mode}" in
  all|--repo-only|--rust-only) ;;
  *) echo "usage: $0 [all|--repo-only|--rust-only]" >&2; exit 2 ;;
esac

if [[ "${mode}" != --repo-only ]]; then
  privd_tree="$(cd "${ROOT}/rust" && cargo tree --locked --package ocservia-privd --prefix none)"
  if grep -Eiq '^(iroh|reqwest|hyper|tonic|postgres|postgres-types|tokio-postgres|sqlx|diesel|sea-orm) ' <<<"${privd_tree}"; then
    echo "privd must not depend on remote networking, Iroh, gRPC, or remote databases" >&2
    exit 1
  fi
fi
[[ "${mode}" != --rust-only ]] || exit 0

if grep -R -n -E --exclude-dir=.cache --exclude-dir=target --include='*.rs' \
  'shell\.exec|command\.run|occtl\.raw|systemctl\.raw|journalctl\.raw|Command::new\([^)]*(request|input|argument)' \
  "${ROOT}/rust/crates/agent" "${ROOT}/rust/crates/privd" "${ROOT}/rust/crates/ocserv-adapter" "${ROOT}/rust/crates/upgrader"; then
  echo "generic execution capability found in Agent privilege boundary" >&2
  exit 1
fi

# Check the program argument, not later test arguments such as TestCrashChild.
if grep -R -n -E --exclude-dir=.cache --exclude-dir=target --include='*.go' --include='*.rs' \
  'Command::new\([^)]*(sh|bash)|exec\.Command\([^,)]*(sh|bash)|exec\.CommandContext\([^,]*,[^,)]*(sh|bash)|docker\.sock' \
  "${ROOT}/control-plane" "${ROOT}/signer" "${ROOT}/rust"; then
  echo "forbidden generic shell or Docker socket surface found" >&2
  exit 1
fi

# Match single assignments rather than accepting a safe-looking line followed
# by an override or a second additive capability/address-family assignment.
unit_assignment() {
  awk -v key="$2" '/^[[:blank:]]*\[/ { service = ($0 ~ /^[[:blank:]]*\[Service\][[:blank:]]*$/) }
  service && $0 ~ "^[[:blank:]]*" key "[[:blank:]]*=" {
    sub(/^[[:blank:]]*/, ""); sub(/[[:blank:]]*=[[:blank:]]*/, "="); sub(/[[:blank:]]*$/, ""); print
  }' "$1"
}

require_assignment() {
  [[ "$(unit_assignment "$1" "${2%%=*}")" == "$2" ]] || {
    echo "$1 must have exactly one $2 assignment" >&2
    exit 1
  }
}

agent="${ROOT}/deploy/systemd/ocservia-agent.service"
privd="${ROOT}/deploy/systemd/ocservia-privd.service"
require_assignment "$agent" 'User=ocserv-agent'
require_assignment "$agent" 'CapabilityBoundingSet='
require_assignment "$privd" 'CapabilityBoundingSet=CAP_DAC_OVERRIDE'
require_assignment "$privd" 'SupplementaryGroups=root'
require_assignment "$privd" 'NoNewPrivileges=yes'
grep -Fxq 'EnvironmentFile=/etc/ocservia-agent/agent.env' "$privd"
privd_exec="$(unit_assignment "$privd" ExecStart)"
privd_exec="${privd_exec#ExecStart=}"
[[ "${privd_exec}" != *$'\n'* ]] || exit 1
[[ "${privd_exec}" == /usr/libexec/ocservia/ocservia-privd\ * ]] || {
  echo "privd ExecStart must launch /usr/libexec/ocservia/ocservia-privd" >&2
  exit 1
}
# Match literal systemd variable references in the unit file.
# shellcheck disable=SC2016
for required_flag in \
  '--agent-uid $AGENT_UID' \
  '--node-id $NODE_ID' \
  '--endpoint-id $AGENT_ENDPOINT_ID' \
  '--controller-command-key-file $CONTROLLER_COMMAND_VERIFICATION_KEY_FILE' \
  '--attestation-key-file $PRIVD_ATTESTATION_KEY_FILE' \
  '--user-password-seal-key-file $USER_PASSWORD_SEAL_PRIVATE_KEY_FILE' \
  '--user-password-seal-key-id $USER_PASSWORD_SEAL_KEY_ID' \
  '--user-password-seal-public-key-sha256 $USER_PASSWORD_SEAL_PUBLIC_KEY_SHA256' \
  '--p12-password-seal-key-file $P12_PASSWORD_SEAL_PRIVATE_KEY_FILE' \
  '--p12-password-seal-key-id $P12_PASSWORD_SEAL_KEY_ID' \
  '--p12-password-seal-public-key-sha256 $P12_PASSWORD_SEAL_PUBLIC_KEY_SHA256'; do
  [[ " ${privd_exec} " == *" ${required_flag} "* ]] || {
    echo "privd ExecStart missing required flag: ${required_flag}" >&2
    exit 1
  }
done
require_assignment "$privd" 'RestrictAddressFamilies=AF_UNIX AF_NETLINK'
require_assignment "$privd" 'IPAddressDeny=any'
[[ -z "$(unit_assignment "$privd" IPAddressAllow)" ]] || {
  echo 'privd must not override IPAddressDeny with IPAddressAllow' >&2
  exit 1
}
require_assignment "$privd" 'StateDirectory=ocservia-privd'
require_assignment "$privd" 'StateDirectoryMode=0700'
require_assignment "$privd" 'ReadWritePaths=-/etc/ocserv /var/lib/ocservia-privd /var/lib/ocservia-upgrade'

# The durable upgrade runner is a fixed on-demand unit: root-owned, bound to
# the committed immutable intent, exec-only handoff, and never installable.
upgrader="${ROOT}/deploy/systemd/ocservia-upgrader@.service"
require_assignment "$upgrader" 'Type=exec'
require_assignment "$upgrader" 'User=root'
require_assignment "$upgrader" 'Group=root'
require_assignment "$upgrader" 'ExecStart=/usr/libexec/ocservia/ocservia-upgrader --operation %i'
if grep -Eq '^[[:space:]]*ConditionPathExists[[:space:]]*=.*\/var\/lib\/ocservia-upgrade\/operations\/' "$upgrader"; then
  echo "the upgrade runner must validate intent in the active binding namespace, not require a legacy path" >&2
  exit 1
fi
require_assignment "$upgrader" 'ProtectSystem=strict'
require_assignment "$upgrader" 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK'
if grep -Eq '^[[:blank:]]*\[Install\]' "$upgrader"; then
  echo "the durable upgrade runner must stay an on-demand unit without an [Install] section" >&2
  exit 1
fi

# Boot recovery only hands an already committed operation to the same runner.
resume="${ROOT}/deploy/systemd/ocservia-upgrade-resume.service"
require_assignment "$resume" 'ExecStart=/usr/libexec/ocservia/ocservia-upgrader --resume'
require_assignment "$resume" 'User=root'
require_assignment "$resume" 'RestrictAddressFamilies=AF_UNIX'
grep -Fxq 'WantedBy=multi-user.target' "$resume"
