# Shared by the root installer and native package pre-install script, before
# tmpfiles can replace missing configuration with package defaults.
node_install_guard() (
  set -eu
  partial() { echo "Incomplete Agent binding ($1); restore the original identity and configuration before installation." >&2; exit 1; }
  conf=/etc/ocservia-agent
  state=/var/lib/ocservia-bootstrap
  identity=/var/lib/ocservia-agent/identity
  [ ! -e /var/lib/ocservia-agent-retirement.json ] || partial 'retirement pending; finish Purge'
  for operation in /var/lib/ocservia-upgrade/operations/*; do
    [ -e "$operation" ] || continue
    case "$(cat "$operation/state" 2>/dev/null)" in
      succeeded|failed|rolled_back) continue ;;
    esac
    # The durable systemd upgrader is the owner of its own native transaction.
    grep -Fq "/ocservia-upgrader@${operation##*/}.service" /proc/self/cgroup ||
      { echo "Resolve the outstanding upgrade $operation before installing." >&2; exit 1; }
  done
  node=''
  if [ -e "$conf/agent.env" ]; then
    [ -f "$conf/agent.env" ] && [ ! -L "$conf/agent.env" ] || partial agent.env
    [ "$(grep -c '^NODE_ID=' "$conf/agent.env")" = 1 ] || partial NODE_ID
    node=$(sed -n 's/^NODE_ID=//p' "$conf/agent.env")
    [ -n "$node" ] || partial agent.env
  fi
  if [ -n "$node" ] && [ "$node" != 00000000-0000-7000-8000-000000000000 ]; then
    printf '%s\n' "$node" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' || partial NODE_ID
    [ "$(grep -c '^AGENT_ENDPOINT_ID=' "$conf/agent.env")" = 1 ] || partial AGENT_ENDPOINT_ID
    grep -Eq '^AGENT_ENDPOINT_ID=[0-9a-f]{64}$' "$conf/agent.env" || partial AGENT_ENDPOINT_ID
    for file in "$identity/endpoint.key" "$identity/controller.endpoint" "$conf/privd.env" "$conf/relays.env" \
        "$conf/controller-command-verification-key.pem" "$conf/user-password-seal-private.pem" \
        "$conf/p12-password-seal-private.pem" "$conf/relay-access-token"; do
      [ -f "$file" ] && [ -s "$file" ] && [ ! -L "$file" ] || partial "$file"
    done
    journal=/var/lib/ocservia-agent/agent.db
    db=/var/lib/ocservia-privd/desired-effects.sqlite3
    key=/var/lib/ocservia-privd/desired-effects.key
    stage=''
    if [ -e "$conf/retained-runtime" ] || [ -L "$conf/retained-runtime" ]; then
      [ -f "$conf/retained-runtime" ] && [ ! -L "$conf/retained-runtime" ] || partial retained-runtime
      stage=$(cat "$conf/retained-runtime")
      case "$stage" in "$node:journal"|"$node:effects") ;; *) partial retained-runtime ;; esac
    fi
    # A completed or interrupted upgrade has already passed the privd command fence.
    for operation in /var/lib/ocservia-upgrade/operations/*; do
      if [ -d "$operation" ]; then stage="$node:effects"; break; fi
    done
    if [ "$stage" = "$node:effects" ] || [ -e "$db" ] || [ -L "$db" ] || [ -e "$key" ] || [ -L "$key" ] ||
        [ -e "$db-wal" ] || [ -e "$db-shm" ] || [ -e "$db-journal" ] || [ -d /var/lib/ocservia-privd/certificates ]; then
      for file in "$db" "$key"; do
        [ -f "$file" ] && [ -s "$file" ] && [ ! -L "$file" ] || partial "$file"
      done
      stage="$node:effects"
    fi
    if [ -n "$stage" ] || [ ! -s "$state/config.json" ] || [ -e "$state/online.json" ] || [ -e "$journal" ] || [ -L "$journal" ] ||
        [ -e "$journal-wal" ] || [ -e "$journal-shm" ]; then
      [ -f "$journal" ] && [ -s "$journal" ] && [ ! -L "$journal" ] || partial "$journal"
    fi
    # Older removals have no marker. A nonempty command journal cannot prove
    # that privd never initialized its execution evidence and revision fences.
    if [ -s "$journal" ] && [ ! -e "$db" ]; then
      runuser -u ocserv-agent -- python3 -I -c '
import sqlite3, sys
with sqlite3.connect("file:/var/lib/ocservia-agent/agent.db?mode=ro", uri=True) as db:
    db.execute("PRAGMA trusted_schema=OFF")
    sys.exit(int(db.execute("SELECT EXISTS(SELECT 1 FROM command_journal)").fetchone()[0]))
' || partial 'cannot establish unused desired-effects.sqlite3 and desired-effects.key from agent.db'
    fi
    if [ "${1:-0}" != 1 ] || [ ! -s "$state/config.json" ] || [ -f "$state/registered.json" ] || [ -f "$state/online.json" ] || [ -f /var/lib/ocservia-agent/agent.db ]; then
      [ -f /var/lib/ocservia-privd/attestation.key ] && [ -s /var/lib/ocservia-privd/attestation.key ] && [ ! -L /var/lib/ocservia-privd/attestation.key ] || partial 'privd attestation'
    fi
    return
  fi
  for file in "$conf/retained-runtime" "$state/registered.json" "$state/online.json" /var/lib/ocservia-privd/attestation.key /var/lib/ocservia-agent/agent.db; do
    [ ! -e "$file" ] || partial "$file without final agent.env"
  done
  for dir in /var/lib/ocservia-vpn-audit /var/lib/ocservia-privd /var/lib/ocservia-upgrade/operations; do
    [ ! -d "$dir" ] || [ -z "$(find "$dir" -type f ! -name '.*.lock' -print -quit)" ] || partial "$dir without final agent.env"
  done
  if [ -e "$identity/endpoint.key" ] || [ -e "$identity/controller.endpoint" ]; then
    [ -s "$identity/endpoint.key" ] && [ -s "$identity/controller.endpoint" ] || partial 'endpoint key/pin pair'
  fi
  # The original durable token/config permits an interrupted enrollment to
  # resume. A fresh token must never adopt leftover credentials.
  if [ ! -s "$state/token" ] || [ ! -s "$state/config.json" ]; then
    for file in "$identity/endpoint.key" "$conf/"*-private.pem "$conf/relay-access-token" "$conf/controller-command-verification-key.pem" "$conf/enrollment-token"; do
      [ ! -e "$file" ] || partial "$file without original bootstrap state"
    done
  fi
)
