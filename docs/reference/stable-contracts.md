# Stable contracts

This document lists the rules that must not break: invariants, protocol generation rules, receipts, and the database artifact and recovery contracts. Operator steps live in [Production deployment](../operations/production-deployment.md), [Agent lifecycle](../operations/agent-lifecycle.md), [Authentication](../operations/authentication.md) and [Incident recovery](../operations/incident-recovery.md). The frozen byte formats are [command authorization v1](../development/command-authorization-v1.md) and [semantic hash v2](../development/command-semantic-hash-v2.md).

Runtime protocol admission, authorization, artifact digests and persistent-state checks apply independently of software version strings. Release qualification and its coverage limits live in [Release policy](../development/release-checks.md#release-policy).

## Contract owners

| Surface | Candidate stable contract and authority | Not a public extension interface |
| --- | --- | --- |
| HTTP | [`openapi.yaml`](../../openapi/openapi.yaml): `/api/v1` resources, request and response schemas, strict JSON decoding, authentication, authorization, idempotency, revisions, Problem responses, pagination, and SSE cursor behavior. [HTTP contracts](#http-contracts) govern error and method precedence, and health/version aliases keep their documented behavior. | Go handler, helper, and package layout, Web store internals, Vue component APIs, and generated client internals. |
| CLI and configuration | `--migrate-only`, `--telemetry-retention-only`, `--telemetry-retention-interval`, `--provision-management-workspace`, `--bootstrap-local-admin`, `--reset-local-admin`, `OCSERV_*`, and mutually exclusive `_FILE` variables (the database URL, certificate-signer token, session key, audit checkpoint key, and audit event key all follow the `_FILE` convention); managed-node `agent.env`, `privd.env`, `relays.env`, and one-shot enrollment or attestation subcommands. [Production deployment](../operations/production-deployment.md) and [Agent lifecycle](../operations/agent-lifecycle.md) define variable names, defaults, secret file permissions, and failure modes. | Undocumented flags, debug or probe switches, test-only environment variables, log phrasing, and direct SQLite table access. |
| Installation and upgrade | The Controller installer prepares a protected deployment and the lifecycle wrapper applies the pinned Compose project. Managed nodes install native DEB or RPM packages. The upgrader verifies the native artifact against the signed command and retains the installed package for rollback. | Temporary staging paths and package build internals. |
| Package names | DEB packages `ocservia-agent_X.Y.Z-1_{amd64,arm64}.deb`; RPM packages `ocservia-agent-X.Y.Z-1.{x86_64,aarch64}.rpm`; `controller-release-{amd64,arm64}.json` and the `amd64` alias `controller-release.json`. | Workspace crate versions such as `0.1.0`, temporary build directory names, or treating container image config IDs as registry manifest digests. |
| Schema and transport | [`proto/ocserv/platform/agent/v1`](../../proto/ocserv/platform/agent/v1) defines the external Agent protocol message field numbers and enums under `FILE` breaking checks (see [Schema sources and generation](#schema-sources-and-generation)). Iroh ALPNs are `ocserv-platform/enroll/1` and `ocserv-platform/agent/1`, with enrollment proof version `1.1` and separately negotiated session versions. [`proto/ocserv/platform/transport/v1`](../../proto/ocserv/platform/transport/v1) (Go/`transportd` Unix socket) and the `Agent`/`privd` local socket are private IPC interfaces paired within a single release and unbound from cross-version breaking checks. | Calling Iroh directly from Go, connecting third-party clients to `transportd` or `privd`, or assuming signed commands accept unknown Protobuf fields automatically. |
| Signing and hashes | [Command authorization v1](../development/command-authorization-v1.md), session grants (`SessionGrantV1` with `session_epoch`), artifact grants (`ArtifactGrantV1`), [semantic hash v2](../development/command-semantic-hash-v2.md), and [privd receipt v1](#privd-receipt-v1) all use RFC 8949 Core Deterministic CBOR transcripts preceded by versioned domain separators. Semantic hash v1 and pre-CBOR binary formats have been removed. Raw Protobuf wire bytes are never used as canonical signing input. | Mutating an existing hash or transcript version to cover new fields, or accepting removed semantic hash v1 inputs. |
| Versions and durable state | Controller and `transportd` ship from a single release commit, and `Agent`, `privd`, and `upgrader` ship together in one verified node package. Cross-version combinations carry no compatibility guarantee. Upgrades and restarts preserve local journals, the root effect store, HMAC and receipt keys, endpoint identities, and revision/fence floors. | Swapping `Agent` and `privd` binaries separately, or using numeric version comparisons as dispatch authorization. |
| Database | [Database contract](#database): PostgreSQL 18.x serialized owner-role migrations, least-privilege runtime role, durable execution receipts, Goose version history, and exact runtime schema-version admission. | Retired backends (including MySQL and MariaDB), down-migrations, automatic force-clean on dirty schemas, cross-engine data migration, or assuming additive DDL is backward compatible across versions. |

## Commands and recovery

### Command states

| Stage | Evidence and meaning |
| --- | --- |
| HTTP `202 Accepted` | The operation, typed signed command, outbox event and audit intent committed atomically. No node execution is implied. |
| Dispatched | `transportd` wrote the frame to the Agent stream. Its acknowledgement confirms the stream write only. |
| Agent accepted / running | The Agent durably recorded acceptance, then marked the command running before calling privd. Neither is terminal. |
| Succeeded / Failed | A terminal result for the exact command is durably recorded. Privileged results require a verified [privd receipt](#privd-receipt-v1), including terminal rejections. |
| Unknown | Evidence cannot settle the outcome: a send lease expired, the stream ended before a terminal result, or a required receipt is absent or invalid. |

Clients render the persisted Operation lifecycle. Recovery retains the original command identity and uses query-only delivery before any authorized retry; see [Matched-release recovery boundary](#matched-release-recovery-boundary) and the [operator procedure](../operations/incident-recovery.md#unknown-command-reconciliation).

### Controller delivery

All Controller-issued commands follow the same delivery pipeline. Either
`operations.Service.Create` (used by configuration, certificate and Agent
upgrade services) or the user and group
service signs and queues a typed command. The outbox worker dispatches it
through `transportd`, and the Agent journal and privd record the resulting
effect.

Backend-owned stores commit the operation intent, typed Protobuf command,
outbox event, and audit intent together in a single database transaction.
Inside the signed envelope, the command idempotency key is the operation ID,
while the HTTP `Idempotency-Key` deduplicates only the API request itself.
Outbox workers claim pending rows using `FOR UPDATE SKIP LOCKED`, acquire a
single bounded lease per node, and commit that claim before calling
`transportd`.

Definite pre-send failures release the claim for retry after one second with
the identical signed envelope. Ambiguous transport errors retain the sending
lease; expiry moves the attempt to `unknown` and triggers a re-signed
`RECONCILE_ONLY` query under the original command ID. Execution results arrive
asynchronously. Retry admission follows the [recovery boundary](#matched-release-recovery-boundary).

Command envelope protocol `1.2` keeps its signed `expires_at` as the immutable
execution deadline. The first transition to `RECONCILE_ONLY` reserves at least
five minutes in the database observation window. Later attempts share that
window, with exponential backoff from 5 seconds to a 60-second cap. Invalid
or missing privileged receipts raise a critical alert and cap automatic
reconciliation at three further attempts. An expired, signed
`RECONCILE_ONLY` command may read authenticated durable evidence under the
current session, capability and owner fence, with a bounded transport timeout.
Both Controller retry admission and privd execution still reject an expired
execution deadline.

The frozen [Command authorization v1](../development/command-authorization-v1.md)
transcript already signs the protocol string, so this revision adds no wire
fields or signing-layout changes. An original `1.1` `EXECUTE_OR_REPLAY` dispatch
can be upgraded during its first recovery because its deadline has not been
renewed. Existing `1.1` recovery envelopes may have lost that deadline: they
remain observation-only, and old signed `RETRY_IF_EFFECT_ABSENT` grants can only
replay a retained root result. Missing or pruned results remain `unknown` and
require operator reconciliation. Deploy matched Controller/transportd and
Agent/privd packages; older nodes may reject the new command revision until
upgraded. The semantic hash format is frozen in
[semantic hash v2](../development/command-semantic-hash-v2.md).

Whenever a database commit acknowledgement is uncertain, the service performs a
bounded readback of the original immutable intent, the specific attempt lease
or completed attempt, or the active connection ID and epoch, failing closed if
the expected record is missing, expired, or superseded. Services never allocate
a replacement intent or call `transportd` to mask a database error, and
repeating bookkeeping for an already committed transition is idempotent even
before an Agent result arrives.

Clients inspect operations through REST, using [platform SSE](#event-streams)
to trigger refreshes. Queue metrics report unpublished count, oldest age, queue
depth and `unknown` count for the authorized workspace. In-memory wakeups
accelerate dispatch; polling every 200 ms and reaping once per second backstop them.

On the Controller side, the configured database backend persists structured
command results alongside their semantic hash version (`2` for canonical CBOR
v2, or `0` for unspecified on legacy non-reconcilable metadata, independent of
database migration numbers; version `1` has been removed and is rejected). Every ingested `command_result`
event must decode cleanly and satisfy all state, identity, hash-version,
digest, size, and timestamp checks, or the entire ingestion transaction rolls
back. Historical `simulation_result` events remain readable; new ingress of
that event type is rejected. Agent-reported timestamps are stored only as historical metadata
without overwriting Controller-observed authority timestamps.

### Agent journal

The Agent records command acceptance and terminal outcomes in its
owner-controlled SQLite database, binding each side effect to a unique
idempotency key, a unique command ID, and a semantic payload hash with its hash
version (v2 only; v1 has been removed and is rejected).
The idempotency key and command ID are enforced as independent unique
constraints, so only an exact match across all bound fields replays a stored
result. Reusing either identifier for a different command, or resending the
same command under a different hash version, is rejected before execution.

Startup checks the journal schema and owner-fence state without scanning
historical rows or recreating missing critical tables. First initialization
atomically publishes a committed journal without replacing an existing file.
Runtime corruption stops command service. Preserve the journal and WAL and
follow [incident recovery](../operations/incident-recovery.md#unknown-command-reconciliation).

Every incoming command is validated and durably persisted as accepted before
its typed effect runs. The journal transitions the record to `running` before calling privd
and commits the bounded terminal result before acknowledging completion; if
persisting that terminal record fails, the Agent reports `unknown` instead of
fabricating a status.

On ingress, both the Controller transport path and the Agent command stream
validate raw Protobuf wire framing before decoding messages, rejecting unknown
fields or known fields with mismatched wire types in both envelopes and nested
payloads. Strict wire checking keeps future schema additions from silently
altering a side-effecting command without an explicit protocol version bump.

When an incomplete journal record is encountered during ordinary replay, the
Agent reports `unknown`. Recovery uses explicit delivery modes: `RECONCILE_ONLY`
inspects durable state without running side effects, and
`RETRY_IF_EFFECT_ABSENT` is permitted only after reconciliation has durably
recorded proof that the effect is absent. If reconciliation finds a matching
completed effect, it returns that result without re-executing the command.

Mutating commands execute serially on the node, with inbound command streams
capped at eight per Agent connection. Delivery mode stays outside the semantic
hash because it governs recovery flow and leaves the command's target side
effect unchanged.

Desired user, group, and configuration mutations enforce independent durable
resource-revision fences, and `ConfigApply` also checks privd's
root-owned prepared, applied, or absent effect record. Reconciliation can
reconstruct a lost Agent journal entry only from an exact durable effect
identity in privd; a matching current configuration file hash by itself never
proves that an earlier command executed.

### Session and command matrix

On the private Unix socket, `transportd` assigns a UUIDv7 `connection_id` before `AuthorizeSession`. The Controller stores that ID with the node and the allocated `session_epoch`. `transportd` uses the same ID in connection events and VPN audit requests, so an exact disconnect releases the persisted term even after a Controller restart.

The table below summarizes runtime admission rules enforced by [`enrollment.Service.AuthorizeSession`](../../control-plane/internal/enrollment/service.go), [`transportd`](../../rust/crates/transportd/src/lib.rs), [`Agent`](../../rust/crates/agent/src/session.rs), and `privd`:

| Offered state | Admission |
| --- | --- |
| Session protocol other than `1.1`, including retired grantless `1.0` | Reject with `INCOMPATIBLE_PROTOCOL` or `UPGRADE_REQUIRED`; deploy matched packages. Session `1.1` is distinct from command envelope `1.2`. |
| Missing or mismatched enrolled sealing descriptors | `CAPABILITY_REJECTED`; no owner session or grant. Local probes do not open a runtime session. |
| Missing/invalid grant, unnegotiated capability or stale owner fence | Reject; refresh the authorized session and owner term. |
| Privileged command without registered receipt capability/key | Reject before dispatch. |
| Unknown command fields, wrong wire types or truncated nested messages | Reject before journaling or effects, even with an otherwise valid signature. |
| Unsupported or mismatched semantic hash | Reject, including removed v1 and same-ID hash-version collisions. |
| Configuration revision drift | Reject stale or gapped transitions; authorization, desired effect and applied configuration revisions remain separate. |
| Historical unattested CSR | Require a fresh attested CSR. Lost P12 download credentials cannot be recovered. |

### Matched-release recovery boundary

Automated query-only reconciliation (`RECONCILE_ONLY`) can settle an ambiguous command only when it recovers an authenticated `privd` receipt or an existing terminal entry in the `Agent` journal. It never infers completion from current daemon health, missing error logs, or database row timestamps. Before marking an operation terminal, reconciliation verifies the exact command ID, semantic hash and version, operation/idempotency identity, authorization revision, owner-fence lineage, `Agent` journal entry, and signed root receipt. If any piece is missing or inconsistent, the operation remains `Unknown`.

While an operation is `Unknown`, operators must pause conflicting writes to that node or resource. Do not delete the local SQLite journal or root effect store, hand-edit database tables, reset node `EndpointID`s, or resubmit the mutation under the same or a new idempotency key. Read-only reconciliation queries are safe. The explicit `RetryIfEffectAbsent` path may be used only after cryptographic proof confirms that no privileged effect occurred on the host (a stopped or healthy daemon does not by itself prove effect absence, and upgrading the node package does not reconcile pending commands). `SessionDisconnect`, `SessionTerminate`, `IpBanRemove`, and `ServiceReload` are never re-executed through that path; privd only replays an existing signed result for them. For step-by-step operator instructions, see [Unknown command reconciliation](../operations/incident-recovery.md#unknown-command-reconciliation).

Before performing a [Controller rollback](../operations/production-deployment.md#rollback), an [Agent rollback](../operations/agent-lifecycle.md#upgrade-and-rollback), or a [database recovery](../operations/incident-recovery.md#database-recovery), stop affected writers and command dispatch, reconcile in-flight work, and preserve both the Agent's SQLite journal and the Controller's operation, command, and result tables. Recover through a forward fix or a planned isolated restore (see [Database and recovery matrix](#database-and-recovery-matrix)), and never delete the local journal or clear replay protection to force an older binary to start. Across upgrades and rollbacks, preserve the matched Agent/privd/upgrader package set, Controller trust, endpoint identity, local journals, and root effect and key state, since replacing package binaries alone does not reconcile unknown commands.

### Controlled session and service operations

Four typed commands govern active VPN sessions, IP bans, and the local daemon:

- `session.disconnect` targets one numeric session ID on one node boot;
- `session.terminate` targets the same identity and also invalidates its reconnect cookie;
- `ip_ban.remove` targets one canonical IPv4 or IPv6 address;
- `service.reload` targets only `ocserv.service`.

Every mutation request supplies a reason string, a unique `Idempotency-Key`, an optional `ttl_seconds` (1 to 300, defaulting to 60), and the current node revision in `If-Match` or `expected_version`. Session commands must also include the boot ID reported by the node API. When the Controller accepts a request, the endpoint returns `202 Accepted` with an asynchronous Operation record. Clients must render that Operation's persisted lifecycle state and never treat initial queueing or transport dispatch as completed execution.

Idempotency keys are scoped to the workspace and bind the target node, typed command payload, expected revision, delivery parameters, acting principal, authorization action, reason, and TTL. Reusing an idempotency key for a different node or mutation payload fails with a conflict. Request and trace IDs identify an individual HTTP attempt and may vary across identical replays.

Before committing the Operation, Command, outbox event, and audit intent, the Controller verifies that the target node holds the matching active capability and that any targeted session or IP ban is present in current observed state. Once the command reaches the node, the Agent revalidates the signed envelope, expiration timestamp, revision, capability, semantic hash, target syntax, and boot identity before forwarding the request to privd.

The privd daemon never executes arbitrary shell strings. It maps the four command types to fixed, bounded argument vectors: `occtl disconnect id`, `occtl terminate id`, `occtl unban ip`, and `systemctl reload ocserv.service --no-ask-password`.

`occtl terminate` exists only from ocserv 1.4.2. The Agent negotiates `ocserv.session.terminate` for a session only when privd reports that version (enrollment keeps the static capability set). The privd daemon rejects a terminate on an older or unparsable version before running a child process, which is a definite failure rather than `unknown`.

Each command requires its corresponding negotiated capability. Duplicate and uncertain deliveries follow the [Agent journal](#agent-journal) and [recovery boundary](#matched-release-recovery-boundary), including the prohibition on re-executing these four kinds after an uncertain outcome.

### Privd receipt v1

Privileged mutations record their state in a bounded, root-only SQLite store
under `/var/lib/ocservia-privd` that never leaves the host. Each
authenticated command record binds the node, command, operation, idempotency
key, action, authorization and effect revisions, semantic payload hash, effect
kind, resource, expiry, and bounded successful result. An exact replay returns
the stored result without repeating the root effect. Records for desired user,
group, and configuration changes also bind the authoritative file transition.

The store's identity is authenticated, so a missing or mismatched database or
HMAC key fails closed. The privd daemon resolves any prepared whole-file
transition before starting another user or group mutation so later writes cannot
overwrite recovery evidence. Only an exact prepared record with a matching
before-state proves that an effect is absent. Operators must keep the generated
HMAC key and SQLite database together during backup, restore, and binary
rollback.

Every terminal privileged response includes a `PrivdResultReceiptV1` covering
either a success or a terminal rejection with error code `privd_rejected` or
`capacity_exceeded`. Transient errors such as an unavailable adapter omit the
receipt and remain non-terminal. For `agent.upgrade`, the initial receipt
records only that the upgrade was "scheduled". The upgrader's final durable
outcome is retrieved later through the attested upgrade-result read.

The privd daemon signs each receipt with a per-node Ed25519 key kept in the
root-owned mode-`0700` state directory as a mode-`0600` single-link regular
file. Key generation uses random bytes written with create-new semantics, file
fsync, atomic rename, and parent-directory fsync. Startup fails if the key's
owner, mode, length, file type, link count, or symlink state is unsafe.

The canonical receipt format is independent of Protobuf wire encoding. It binds
the node, command, operation, idempotency key, semantic hash, command and result
kinds, exact result digest, effect identity and revision, acceptance and
completion timestamps, and certificate-specific digests. The root effect store
commits the exact result bytes and signed proof before returning success. On an
exact duplicate request, it replays those identical bytes and signature.

The Agent treats this proof as opaque bytes. It commits the result and proof
together in a single SQLite journal transaction for later replay, and marks the
command unknown if the proof is missing or malformed. The transportd daemon checks
only the bounded shape and version before forwarding the payload unchanged.

On the Controller, the result handler reconstructs the canonical transcript. It
accepts a privileged terminal outcome (`SUCCEEDED` or `FAILED`) only when its
claims match the issued command and the signing key is a separately registered
key for that node. Acceptance and activation allow five minutes of clock skew. An accepted command may complete up to five minutes after
execution expiry. Completion must be at or after acceptance, and key
revocation is enforced at its recorded time. If verification fails, the
Controller emits audit and security-alert records and routes the command into
reconciliation without advancing desired state.

During reconciliation, the Agent first queries privd for the exact
authenticated effect record. When a matching root record exists, privd returns
the original result bytes, receipt, and signature, which the Agent atomically
restores to its local journal before reporting a terminal result. Read-only
observation of desired effects can prove that an effect never took place and
unlock a safe retry. Synthesizing a privileged success or failure still requires
the original receipt. If root evidence is missing or conflicting, the command
stays unknown.

The privd daemon signs an RFC 8949 Core Deterministic CBOR map preceded by the
ASCII domain string `ocservia/privd-result-receipt/cbor.v1` and a NUL byte
(`0x00`), independent of Protobuf marshal output. Result payload digests
(`result_cbor_sha256`) are computed separately as SHA-256 over
`ocservia/privd-result-payload/cbor.v1\0` followed by the deterministic CBOR
encoding of `{result_kind, payload}` for the typed command result (empty map
`{}` for `MUTATION` and `ERROR` result kinds).

The `PrivdResultReceiptV1` CBOR map binds `receipt_version` (`uint32`),
`node_id` (16B UUID), `privd_attestation_key_id` (UTF-8), `command_id` (16B),
`operation_id` (16B), `idempotency_key` (16B), `semantic_payload_hash_version`
(`uint32`), `semantic_payload_sha256` (32B), `command_kind` (`uint32`),
`result_kind` (`uint32`), `terminal_state` (`uint32`), `result_cbor_sha256`
(32B), `error_code` (UTF-8 string, max 128 bytes), `effect_sequence` (`uint64`),
`accepted_at_seconds`/`accepted_at_nanos`,
`completed_at_seconds`/`completed_at_nanos`, `replayed` (`bool`), and optional
`certificate` (`null` when absent). When present, `certificate` is a CBOR map
containing `certificate_id` (16B), `csr_der_sha256` (32B for successful
`CERTIFICATE_CSR`; empty 0-byte string for `CERTIFICATE_P12`,
`CERTIFICATE_REVOKE`, and failed CSR), and `public_key_sha256` (same length
rule). UUIDs are 16-byte UUIDv7 values, digests and Ed25519
public keys are 32 bytes, and signatures are 64 bytes. The complete canonical
transcript is bounded to 2048 bytes and the encoded proof to 64 KiB. Unknown
receipt versions, out-of-range enums, lengths, or timestamps fail closed, and
unknown Protobuf fields are excluded from the transcript.

Establishing key trust requires a random one-time Controller challenge
bound to the installation token and consumed through
`POST /api/v1/node-bootstrap/attestation` and `POST /api/v1/node-bootstrap/register`
(see [One-token installation](../operations/agent-lifecycle.md#one-token-installation)).
The bootstrap endpoints enforce bounded per-process request and in-flight
budgets. Exceeding a budget returns `429` and `Retry-After` before any body
parsing or database work.

The helper ships inside the `ocservia-privd` binary (`attestation-registration`), so verified package
installs and rollbacks never lack the provisioning tool. The Agent cannot read
the key or credential, so it cannot register a self-chosen key.

Active keys are retained with explicit states (`active`, `retired`, `revoked`),
and explicit revocation clears active trust and increments the node authorization
revision. The initial key registration path runs once per installation via
[Enroll the node](../operations/agent-lifecycle.md#enroll-the-node).

Production runs have no legacy-success fallback, and historical certificate rows
remain read-only history until a new attested CSR is generated. Rolling back
requires stopping privileged dispatch, reconciling unknown work, and restoring
the Controller, Agent, privd, root effect store, and key state as a matched set
without ever rolling back a single peer in isolation.

### Provisioned trust

Both node services refuse to start in production unless the pinned Ed25519
public key and the purpose-separated sealing keys are configured. At startup,
privd derives each RSA public key from its private key, checks it against the
enrolled fingerprint, and rejects reused key pairs. The command verification
key is loaded through descriptor-relative, no-follow operations, while sealing
keys must be root-owned regular single-link files with private permissions and
safe directory ancestry. The privd daemon also reads `NODE_ID` from its
configuration and rejects otherwise valid Controller proofs issued for any other
node. Enrollment signs and persists both public-key descriptors so that
subsequent session and password operations fail closed if the advertised or
selected key ID diverges from the enrolled binding.

When updating `/etc/ocserv/ocpasswd`, privd writes a single-link `root:root`
mode `0600` regular file using descriptor-relative, no-follow file operations,
rejecting any existing file or parent directory with unsafe ownership,
permissions, hardlinks, or symlinks.

## Configuration and node TLS

### Planning

Configuration planning renders a typed template for a target node, checks the
node's current configuration revision and advertised capability matrix, and
dispatches the immutable candidate to the Agent for side-effect-free
validation. Templates are restricted to an allowlisted set of ocserv
directives, with node-scoped variables referenced as `${NAME}` and
secret-bearing directives represented by structured `SecretRef` objects; the
API rejects inline secret values and caller-chosen target paths. Rendering is
deterministic so equivalent inputs always produce identical canonical output
and the same SHA-256 candidate hash.

Configuration planning and apply operate exclusively on the
[complete node-local TLS profile](#node-local-tls-provisioning)
(`CompleteConfigPlan` and `CompleteConfigApply`, capabilities
`ocserv.config.complete.plan` and `ocserv.config.complete.apply`). During
planning, `privd` resolves immutable protected TLS bundles on the node, writes
the full materialized candidate to a temporary file next to the fixed ocserv
configuration, checks every directive through a bounded structural parser, and
runs the fixed ocserv binary to validate the complete native configuration
without omitting directives or emitting partial-validation warnings. `privd`
deletes the temporary file as soon as validation finishes, compares the active
configuration bytes before and after the check, and rejects the plan if
the underlying file changed in the meantime. Planning never modifies the active
configuration file or reloads ocserv. Its validation result returns both the
logical candidate hash and the exact materialized file hash, which are bound
alongside the plan ID, previous file hash, revision, and expiry into the
subsequent apply operation. Nodes that do not support the complete profile
reject these commands outright with no fallback to legacy `ConfigPlan` /
`ConfigApply` execution (deprecated Protobuf tags `103` and `104` remain frozen
for historical wire decoding and are not authorized or dispatched).

Calling `GET /config-plans/{plan_id}` returns the candidate hash, operation
state, validation status, warnings, and a secret-safe diff that omits both
`SecretRef` keys and active secret values. An authorized administrator can apply
only a plan that has validated cleanly and remains unexpired. The operation binds
the candidate hash, node ID, expected revision, and expiration time. Planning
and apply never mask a stale caller revision by re-reading and substituting the
current revision.

### Apply and rollback

Applying a configuration requires current authorization and an unexpired, remotely validated plan. Within a
single transaction, the Controller locks the node row, re-verifies the
configuration revision, validation fingerprint, negotiated capability, and
automation lock, rechecks the active identity and session, and commits the Operation, signed
`CompleteConfigApply` command, outbox entry, audit intent, and apply record,
pinning the plan ID, logical and materialized hashes, previous file hash,
revision, and expiry. Root revalidates both the immutable TLS bundle and the
full native configuration, while frozen historical command and receipt formats
stay unchanged for verification.

On the node, privd never accepts a caller-supplied file path or executable
name. The private Agent–privd IPC carries the binary config fingerprint;
telemetry continues to report it as lowercase hexadecimal. Holding the fixed
configuration lock, privd:

1. Verifies the active file's fingerprint.
2. Backs up the bytes it verified and writes the staging file in the same
   directory with preserved permissions and ownership.
3. Fsyncs the staged file, atomically renames it into place, and fsyncs the
   parent directory.
4. Reloads the fixed ocserv service.
5. Verifies the parser check, systemd unit status, and an `occtl` session query.

The privd daemon keeps up to ten successful backup files per node.

If the reload or post-reload health check fails, privd restores the exact
backup bytes, reloads the service, and re-verifies the fingerprint and health
probes before returning `rolled_back`. If restoring the backup or verifying the
rolled-back service also fails, privd returns `failed_critical`. The Controller
then locks configuration automation for that node and raises a critical alert.
The operator response is in
[Plan and apply a configuration](../operations/agent-lifecycle.md#plan-and-apply-a-configuration).

Every queued apply increments a monotonic desired effect revision, including
attempts that end in `rolled_back` or `Unknown`. This desired effect revision is
tracked separately from the applied configuration revision, so an
`A -> B -> A` configuration rollback still advances the effect revision and
never reuses an earlier number. The privd daemon durably binds
`config_apply / ocserv.conf / desired_revision` to the command ID, idempotency
key, and semantic hash so applied and rolled-back evidence remains valid even
after the command's authorization proof expires. Recovery can extend the
database observation window while retaining the original signed execution
deadline, as described in [Controller delivery](#controller-delivery). Matching
file contents or a reconstructed Agent journal cannot make an expired command
authorization executable again.

### Complete profile contract

The complete configuration profile is gated by dedicated capabilities and typed
Protobuf payloads. Older nodes reject complete-profile commands without falling
back to v1. Existing v1 payloads, hashes, and receipts remain untouched.
Advertising a capability at handshake time does not bypass runtime validation
when a command executes.

Within the finite grammar of the complete profile, configurations may use plain
authentication against `/etc/ocserv/ocpasswd`, the fixed `/run/ocserv.socket`
control socket, and operator-provisioned node-local TLS material. Unknown or
duplicate directives, `include` statements, hook scripts, caller-chosen file
paths, and unresolved `SecretRef` entries are rejected.

Each opaque TLS reference binds an immutable version, node UUID, allowed
directive slot, public certificate fingerprint, and SPKI fingerprint. The privd
daemon resolves file paths strictly beneath its fixed root-owned trust
directory and rejects unsafe parent permissions, symlinks, hardlinks, wrong file
ownership or modes, missing versions, mismatched node or slot bindings, expired
certificates, or private keys that do not match the public certificate. Private
key bytes and digests of private key material never enter command payloads, API
responses, audit logs, or Controller database tables. The on-disk bundle
manifest is only a local trust input, read under a shared file lock that
prevents version removal or replacement while a plan, apply, or rollback is in
progress.

The protocol keeps three digests distinct: the logical candidate identity
(which pins the node, directive values, reference UUIDs, versions, and public
fingerprint bindings), the exact materialized file hash, and the signed command
semantic hash. The committed operation binds the plan, both configuration hashes,
expected current revision and expiry in the same transaction as command, outbox
and audit. The domain service revalidates the caller's session and resource
permission. Reusing an idempotency key returns the original operation only for
the same intent; different content conflicts. A fresh key must still satisfy
current plan, node revision and active-operation guards.

If any command, hash, fence, root effect, journal, or receipt evidence is
missing or inconsistent, the operation stays `Unknown` and is never cleared
automatically or resent as a fresh mutation.

### Node-local TLS provisioning

Nodes supporting the complete profile negotiate `ocserv.config.complete.plan`
and `ocserv.config.complete.apply`, enforcing all invariants from the
[complete profile contract](#complete-profile-contract). The operator steps are
in [Configuration and TLS operations](../operations/agent-lifecycle.md#configuration-and-tls-operations).

The complete profile runs ocserv's worker under a dedicated unprivileged
`ocservia-vpn` system user whose primary and sole group is `ocservia-vpn`.
Complete-profile configurations pin ocserv's worker account to `ocservia-vpn`
while leaving the `ocservia-agent` and `ocservia-privd` service accounts and
capabilities unchanged.

The file ownership, mode and certificate requirements for the node-local
bundle, and the provisioning helper, are in
[Provision node-local TLS](../operations/agent-lifecycle.md#provision-node-local-tls).

The bundle reference's public `key_path` metadata is formatted as lowercase hex
digests:

```text
<node UUID>/<certificate DER SHA-256>/<SPKI DER SHA-256>/<CA DER SHA-256 or none>
```

On a server that is already running, initial activation of the complete profile
or any change to the TLS reference or version requires a separately authorized
maintenance restart, because `SIGHUP` does not reload startup-only bindings and
no Agent or privd command restarts the daemon.

In a complete-profile template, `server-cert`, `server-key`, and optional
`ca-cert` all reference the same `SecretRef` UUID, and privd's root resolver
maps each directive to its fixed file slot within that bundle. When creating a
plan, the Controller resolves the reference's current version and pins it in
the signed command so a subsequent `SecretRef` rotation does not alter an
existing plan. Both planning and apply reject any candidate that changes the
TLS path or version, listener ports, authentication method, worker account, or
control socket path relative to the active `/etc/ocserv/ocserv.conf`. They also
fail closed if the active file contains `include` directives, virtual hosts,
duplicate directives, or settings outside the finite grammar.

Every complete-profile template must specify `auth`, `cookie-timeout`,
`device`, `dns`, `ipv4-network`, `max-clients`, `max-same-clients`,
`server-cert`, `server-key`, `socket-file`, `tcp-port`, and `udp-port`, and may
optionally include a single `route` directive set to one canonical IPv4 CIDR or
`default`. The `auth` and `socket-file` directives are locked to their fixed
production paths, and callers cannot supply custom TLS file paths, `include`
directives, or hook scripts.

## Enrollment and transport

### Enrollment

The installation and bootstrap flow issues a single-use `oit1_` root
installation token via `POST /api/v1/node-bootstrap-tokens` (`installation`
defaults to `true`; explicit `installation: false` and legacy `obt1_` bootstrap
tokens are retired and rejected). The token is persisted only as a SHA-256
digest and remains unbound until a valid endpoint possession proof arrives. When
the token creation request specifies the optional `expected_endpoint_id`, the
Controller rejects any other endpoint before consuming the token. In a single
database transaction, enrollment commits the endpoint binding, node row, sealing
keys, advertised capabilities, token consumption, and audit event. The
Controller rejects any `EndpointID` already present in its database regardless
of node state, so an enrollment token can never re-enroll an endpoint that has
already been bound or revoked.

For token-only installation, the `oit1_` root token is paired with an HTTPS
Controller origin. The root installer exchanges it through
`POST /api/v1/node-bootstrap/config` for pinned Controller identity, public
command key, Relay configuration, and a one-way derived `obt2_` Agent enrollment
token. Only the child-token hash is persisted. Its atomic consumption
immediately creates and activates (`nodes.status = 'active'`) one node;
EndpointID possession proof and sealing-key bindings remain mandatory. The
Controller, `transportd`, and `Agent` accept only `obt2_`-prefixed child
credentials on the enrollment ALPN and reject `obt1_` or bare unprefixed tokens.
The `oit1_` root token never enters Agent-readable files or command arguments.

`POST /api/v1/node-bootstrap/attestation` produces a node-bound root
registration challenge; `POST /api/v1/node-bootstrap/register` verifies the
`PrivdAttestationRegistrationV1` signature and registers only the node's first
active `privd` attestation key. The first registration must complete within the
original TTL. Exact same-endpoint/same-key recovery remains possible after
expiry, but a different or revoked key cannot be registered using that token.
`POST /api/v1/node-bootstrap/status` returns only that bound node's readiness.
All four endpoints are bounded, rate-limited, no-store,
credential-authenticated without an administrator browser session, and reject
Agent child credentials.

Manual Agent CLI recovery pre-generates or loads the long-lived endpoint
identity on the host (`--prepare-enrollment`), then uses the retained protected
`obt2_` child credential through `--enrollment-token-file`. The standard
installer accepts `oit1_` installation tokens or retained bootstrap state, never
`install.env` or operator-supplied child-token configuration. Once consumed, an
`obt2_` enrollment token may be replayed only by that same `EndpointID` while
the node has not yet transitioned to another endpoint or state, and it returns
the committed node ID. The command lines are in
[Enroll the node](../operations/agent-lifecycle.md#enroll-the-node).

On the node, the Agent stores its endpoint private key inside an owner-only
local directory alongside the pinned Controller `EndpointID`. Through the
enrollment ALPN, the Agent submits the token and public Agent metadata together
with an Ed25519 signature produced by its Endpoint `SecretKey` over a
versioned, domain-separated canonical transcript that binds the token digest,
`EndpointID`, protocol version, Agent metadata, environment, nonce, timestamp,
and sorted capability list. The Controller verifies this signature directly,
treating the `EndpointID` reported by `transportd` as an additional channel
binding.

The token file passed to the Agent must be a protected regular file (an absolute
non-symlink path readable only by the Agent user, or owned by root and
group-readable by the Agent group). See
[Recover an uncertain enrollment response](../operations/agent-lifecycle.md#recover-an-uncertain-enrollment-response)
before retrying an interrupted enrollment.

Within a workspace, node names are unique among non-revoked nodes. After
revocation, a fresh installation may reuse the name but must create a new
endpoint identity and node UUID. Old endpoints cannot re-enroll, and historical
audit records remain bound to the original node.

Local Remove preserves identity, credentials, configuration and runtime data for
reinstallation. Local Purge is independent of Controller revocation: it stops
audit production, bounds the existing uploader's final drain to 60 seconds, and
requires separate authorization to discard any records without Controller
commit acknowledgment. Controller unavailability does not prevent an explicitly
authorized offline Purge. Debian native purge also cleans retained local data
after package removal, but refuses pending or unreadable audit queues rather
than implicitly accepting loss. Shared systemd journal logs and the lifecycle
lock remain; ocserv and Controller history are never removed by Agent cleanup.
See [Agent lifecycle](../operations/agent-lifecycle.md#remove-a-node-package).

To revoke a node from any non-revoked state, call
`POST /api/v1/nodes/{node_id}/revocation` with an authorized session and a
nonempty reason.
Revocation is recorded durably in the database, blocks future handshakes, and
instructs `transportd` to close any active connection. The database transaction
also queues a durable trust-convergence task, so receiving a `503` from the
revocation endpoint after commit indicates only that `transportd`
synchronization is still pending. The database state change itself remains
committed. The background worker retries the exact trust revision until
`transportd` replies `applied` with that retained state and revision. Stale or
rejected responses stay pending, and a revoked node's connection closes only
after its exact tombstone is applied. Controller event ingress checks every
incoming event's node ID and `EndpointID` against active database trust,
rejecting events from any lingering revoked session before convergence finishes.

Trust updates are idempotent for the exact node, endpoint, state and revision.
The durable task records acknowledged update and close steps separately; a
failed close retries without resending the update. `CloseNode` returning
`NOT_FOUND` satisfies current absence, without proving which request closed
the connection. `GetNodeConnection` is a snapshot, not a historical receipt.
Restart loads authoritative trust but does not settle lost acknowledgements.

Claims use the database wall clock, a renewable 10-second lease and a retained
attempt counter. Late responses cannot complete a superseding intent; losing
the lease cancels the RPC. Persistence errors leave the task pending without
undoing revocation. See [incident checks](../operations/incident-recovery.md#revocation-committed-with-synchronization-pending).

During the regular Agent handshake, the Agent advertises its supported
capabilities and the Controller returns the sorted intersection with the node's
registered database capability set, so advertising unknown capabilities
never blocks enrollment or connection. Under handshake protocol `1.1`, the
Controller signs that negotiated subset, the `EndpointID`, node ID,
authorization revision, `session_epoch`, and expiration time into
`SessionGrantV1` after opening the connection owner term. Both password sealing
descriptors must match enrollment; there is no read-only fallback for missing
descriptors. `transportd` rejects protocol `1.0` before calling the Controller;
the Controller independently returns `INCOMPATIBLE_PROTOCOL` if it receives
that protocol version. Grantless sessions are not accepted.

Configuring `OCSERV_CONTROLLER_ENDPOINT_ID` enables the HTTP enrollment routes
(which otherwise return `404`) and starts the trust service on
`OCSERV_TRUST_SOCKET` in the Controller process. Aside from one-shot
database maintenance commands, production startup fails if the endpoint ID is
omitted:

```text
OCSERV_CONTROLLER_ENDPOINT_ID=<64 lowercase hex characters>
OCSERV_TRUST_SOCKET=/run/ocserv-trust/control-plane.sock
```

Configure `OCSERV_TRANSPORT_UID` and `OCSERV_TRANSPORT_GID` with the exact
numeric UID and GID of `ocservia-transportd`; production startup refuses a
missing transport identity or a transport UID that matches the Controller UID.
The directory housing `OCSERV_TRUST_SOCKET` must already exist, be owned by the
control-plane user without group or world write permissions, and remain
separate from the transport socket directory so a compromised transport process
cannot replace the trust socket. The configured `OCSERV_CONTROLLER_ENDPOINT_ID`
must match the public key derived from `ocservia-transportd`'s controller key.
When connecting over the Unix domain socket, both peers verify the remote
process UID, the socket file's UID, GID, and mode, its non-writable directory
ancestry, and its stable device and inode numbers. Graceful shutdown unlinks
only the specific socket inode created by that server instance.

Before running database recovery, stop new node enrollments and allow pending
trust transitions to converge. Keep all consumed token records, endpoint
bindings, node capabilities, and revocation history intact.

### Transport

`ocservia-transportd` manages a single Iroh endpoint that routes only
`ocserv-platform/enroll/1` and `ocserv-platform/agent/1`, exposing a versioned
gRPC service to the Go Controller over a mode `0660` Unix domain socket so Go
packages never import Iroh types directly. The daemon holds no database client
or database credentials. Both its administrative socket and the trust socket enforce exact configured peer UIDs. The transport and control-plane
containers share the numeric `ocservia` group (GID `65532`) under distinct
non-root UIDs, so only group members can traverse the runtime directory and
reach the socket path. Group membership grants only filesystem traversal and
never substitutes for peer UID authentication.

The Controller identity key is passed via `--key-file`, pointing to an absolute,
non-symlink regular file owned by the service user with zero group or world
permission bits and containing either 32 raw bytes or 64 lowercase hexadecimal
characters. The key file stays out of container images, the source tree,
command-line flags, and logs. At startup, the daemon logs only the derived
public endpoint identifier.

In the normal database-backed lifecycle, `ocservia-transportd` starts with
`--trust-socket /run/ocserv-trust/control-plane.sock`,
`--control-plane-uid 65534`, and `--control-plane-gid 65532` (where endpoint
IDs are 32-byte lowercase hexadecimal public keys and node IDs are UUIDv7
values). Under this configuration, the Iroh connection hook admits known Agent
`EndpointID`s from a bounded authoritative snapshot and keeps the Agent ALPN
fail-closed until the initial snapshot synchronization completes. On a snapshot
miss, an Agent must pass a Controller trust check under the pre-auth budget
before normal session authorization. This allows the first session after
enrollment to establish its owner fence. Enrollment connections use the same
budget for local admission and query the Controller only after application-layer
frame validation.

Both sides of the trust socket verify peer and filesystem identity. The trust
client checks the socket file and server UID, and the Controller trust server
verifies `transportd`'s UID. Both require a non-symlink Unix socket with exact
UID, GID, and mode beneath trusted, non-writable parent directories, and both
reject any pathname identity change during connection setup.

`transportd` always requires `--trust-socket` and one to eight
`--controller-verification-key-file` flags so all authorization and trust
updates flow from the live Controller database, and refuses a missing or
unreachable trust socket. Under `--trust-socket`, the Controller issues signed
protocol `1.1` session grants and revocations over the Unix socket boundary,
which `transportd` cannot mint on its own.

For isolated local development, `--relay-mode default` uses the public relay
set and is never used in production. `--relay-mode disabled` is for isolated
direct-path tests. The
endpoint enforces bounds on handshake payload size and duration, frame and
flow-control windows, remotely initiated streams, active connections, idle
timeout, connection rate, event retention, and UDS subscribers. Trust admission
is divided into five independent classes: known-Agent handshake, Agent
authorization, Agent registration recheck, unknown-enrollment pre-auth, and
enrollment completion. Each class maintains its own rolling rate window,
concurrency semaphore, bounded metrics, and rejection reason, so unknown
enrollment traffic can never consume capacity reserved for enrolled Agents.
When the bounded identity table fills, new unknown identities are shed without
evicting existing entries. Each class keeps in-process counters for accepted
attempts, rate and capacity rejections, and checks in flight, keyed only by the
fixed class name and never by raw `EndpointID`s or tokens. `transportd` does
not export these counters as metrics.

On the enrollment ALPN, `transportd` reads a single bounded application frame
under a strict deadline to extract the format-checked one-time token. Still
within the unknown pre-auth budget, the Controller first verifies the endpoint
possession proof and confirms that the token is unconsumed without mutating
database state. Only after that read-only authority check succeeds does the
request enter the enrollment-completion class, where a second transactional
call locks and atomically consumes the token alongside the durable node write,
rejecting any concurrent or subsequent replay. Node activation, revocation, and
endpoint rotation advance the synchronized trust snapshot, and revoked
identities remain fail-closed even if the Controller becomes unreachable.
Direct and Relay connections share the same internal admission classes. Relay
authentication is only defense in depth; it does not establish an Agent
principal or tap reserved Controller capacity.

Connection status queries return the Agent instance ID, active direct or relay
path with path details, RTT, connection establishment timestamp, and last-seen
timestamp, together with the negotiated capability set, authorization revision,
and signed-session expiration time. Database-backed sessions accept a nonzero
revision and expiry only from the Controller handshake response. Before
opening an Agent stream for command dispatch or artifact transfer, `transportd`
verifies the session mode, negotiated capability, authorization revision, and
grant expiry, and closes any connection whose retained session grant is
superseded by a higher authoritative trust revision.

Calling `SendCommand` returns as soon as `transportd` writes the command frame
to the Agent stream and closes the send side, before the Agent accepts or
executes the command. The Agent's execution outcome is read asynchronously and
published later as a `command_result` event. If a command stream closes early,
times out, or yields a malformed frame before a terminal event, `transportd`
emits an `unknown` result. A command stream carries exactly one terminal frame;
a Heartbeat or any other non-result frame on it is malformed and is never
published as telemetry. In every such case `transportd` emits the `unknown`
result that the Controller must reconcile instead of treating it as a clean
failure or resending it as a new command.

Trust synchronization calls return `applied`, `stale`, or `rejected` along with
the exact retained state and revision, and connection side effects run only
after an authoritative transition advances that retained state. Once an
`EndpointID` is revoked, its tombstone and original node binding are permanent:
a stale message or a higher-revision `Active` update cannot reactivate or
rebind a revoked endpoint.

Production launchers configure one dedicated Relay URL (`RELAY_URL_A` /
`OCSERV_RELAY_URL_A`). Dependency and Relay build inputs are described in
[Relay build](../architecture.md#relay-build); lifecycle and recovery steps
live in [Production deployment](../operations/production-deployment.md#dedicated-relay)
and [Incident recovery](../operations/incident-recovery.md).

### Controller history compaction

The Controller scheduler compacts aged terminal command payloads, retired-node
snapshots, and aged audit/security detail in periodic background passes that
process bounded, indexed batches inside short transactions in the single active Controller. Existing telemetry retention keeps its established
14-day raw, 90-day five-minute, and 13-calendar-month hourly windows.

Compaction replaces eligible non-`config_plan` terminal command payloads with an
evidence header after `OCSERV_COMMAND_DETAIL_RETENTION_DAYS` (default 90,
range 30 to 365) once expired and free of active/unknown attempts or pending
projections, retaining command identities, signatures, semantic hashes,
revisions, and receipts. Retired-node cleanup
(`OCSERV_RETIRED_NODE_RETENTION_DAYS`, default 90, range 30 to 730) deletes
bounded session snapshots for revoked nodes while keeping node and endpoint
tombstones. Audit and security-event compaction
(`OCSERV_AUDIT_RETENTION_DAYS`, default 365, range 90 to 2555) re-authenticates
compacted rows under the `ocservia/audit-detail-compaction/v1` MAC domain while
keeping hash-chain and checkpoint verification intact.

## Telemetry

The unprivileged Agent streams read-only node observations to the Controller.
Every 30 seconds it emits a bounded telemetry batch over a dedicated
unidirectional Iroh stream. The Web console queries the persisted data through
the HTTP API.

A confirmed disconnect of the current transport session marks the node offline immediately. A node also appears offline once its most recent heartbeat is older than 90 seconds
or if it has never reported one. The API computes freshness (`fresh`, `stale`,
`never`) at read time. Background scheduler maintenance persists the offline
state transition separately.

The Agent reports CPU busy time as the fraction of aggregate CPU ticks since
the previous sample (idle and I/O wait excluded), used memory as total minus
available bytes, and summed RX/TX byte counters for non-loopback interfaces.
RTT is measured on the selected transport path in milliseconds. Unavailable
measurements are omitted. Historical samples use the Agent observation time.

### Data classes and limits

- The fleet counts current sessions only on online nodes with fresh observations. Other observed sessions are last known; never-observed nodes do not establish a count. `trust_status` (`pending`, `active`, `revoked`) reflects enrollment, not connectivity: a disconnect does not revoke trust. Connection ownership, observation age and the ocserv service state are independent.
- Host RX/TX are cumulative counters. The console derives rates from adjacent raw samples only, leaving gaps for missing intervals and counter resets. Neither host counters nor their rollups measure VPN quota usage. The Agent omits unmeasured path RTT. For HTTP compatibility, node path and session responses keep their required numeric fields. A true `rtt_missing`, `bytes_in_missing`, or `bytes_out_missing` marks its corresponding zero as a placeholder, not a measurement; it does not change stored telemetry or quota accounting.
- Telemetry separates security observations, current health snapshots,
  aggregate metrics, and raw history into distinct priority tiers.
- The local Agent buffer is capped at 64 MiB, and buffered telemetry is
  eligible for offline recovery for at most five minutes. When the buffer fills,
  the Agent evicts the oldest raw history before dropping aggregate, health, or
  security records, and reports the resulting drop counts.
- Each wire batch is bounded to 512 KiB. High-cardinality session, username,
  and client IP attributes belong only to the node session read model and are
  never attached as metric labels.
- In PostgreSQL, raw telemetry samples land in monthly table partitions.
- Accepted snapshots reconcile sessions, IP bans, users and groups atomically:
  absent entries are removed and unchanged current rows are not rewritten. The
  accepted snapshot supplies the observation time for unchanged rows. Session
  history still advances the last sighting, and VPN usage is recorded before
  reconciling the current rows. The owner initialization grants the Controller
  column-level update access to the mutable ban, observed user and group fields.
- Ingestion marks changed five-minute buckets, including late samples. Maintenance
  recomputes up to 4,096 dirty buckets per pass and derives affected hours from
  five-minute rollups weighted by sample count. Five-minute and hourly retention
  remain 90 days and 13 months.
- The restricted Controller refreshes the current UTC month and the following
  two months using the database clock. The owner runs `--telemetry-retention-only`
  (scheduled every `24h` by default via `OCSERV_TELEMETRY_RETENTION_INTERVAL` /
  `--telemetry-retention-interval`, `1h` to `168h`, in the production Compose
  `telemetry-retention` service) to detach an expired month concurrently, preserve
  its rollups, and drop it. A durable marker lets the owner resume an interrupted
  retirement. The former default partition remains readable as a historical table.
- On ingress, the Controller accepts snapshot, metric, and
  security-observation timestamps ranging from 14 days in the past up to five
  minutes in the future. It rejects out-of-window events before selecting a
  partition.

### Transport ingestion recovery

Before advancing its durable event cursor, the Controller classifies any
authenticated transport ingestion failure. Transient database or transaction
errors leave the cursor at its previous position and trigger bounded reconnect
backoff.

When an event carries a permanently invalid business payload, the Controller
rolls back the payload write, records bounded quarantine metadata without the
raw payload, and advances the durable cursor within the same transaction. It
raises a high-severity security alert for each quarantined event. This keeps a
malformed payload from one node from stalling ingestion for the rest of the
fleet.

Clients read workspace fleet totals from `GET /api/v1/nodes/summary` and
node detail from `GET /api/v1/nodes/{node_id}`. `GET /api/v1/nodes` pages by
ID, name or heartbeat and accepts name/ID search and trust, connection,
freshness, path and Agent-version filters. The node `sessions` resource pages
by session ID or connection start and searches session ID, username and IP
addresses. The node `ip-bans` resource pages by IP address and searches its
canonical text. Continue a cursor with the same search, filters and sort;
pagination reads live data, not a point-in-time snapshot.

Historical series are queried from the node `telemetry` resource with a
required metric name, a resolution of `raw`, `5m` (default), or `1h`, and RFC
3339 bounds `since` (inclusive) and `until` (exclusive). The default range is
the 24 hours ending now, or ending at `until` if specified. Ranges are limited
to 366 days. Rollups are selected by bucket start. The resource returns the
latest 2,000 points in the range, ordered from oldest to newest. The Web console
selects an automatic resolution from the range and this limit (assuming a
30-second raw cadence), while retaining manual resolution selection. It shows
returned sample or bucket timestamps and warns at the cap; exactly 2,000 points
cannot distinguish a full result from truncation without additional API metadata.

Clients use [platform SSE](#event-streams) as an invalidation signal, not as
authoritative telemetry state.

### VPN audit history

VPN lifecycle and optional conntrack audit records use a separate Agent-initiated bidirectional Iroh stream after the fenced handshake. A frame contains a four-byte big-endian size and one `VpnAuditBatch` with up to 32 events. The transportd daemon binds the batch to its authenticated peer, node, connection ID, and owner epoch. The Controller locks the active endpoint binding and checks the current active connection and epoch inside the PostgreSQL transaction. The reply contains the ordered event IDs from the committed batch. A missing or mismatched reply leaves the local SQLite records available for retry. A node and event ID uniquely identify a stored record within its audit category.

The administrator can query `GET /api/v1/audit/vpn`. Results use `items` plus `page` (`has_more` and optional `next_cursor`); the cursor remains opaque and specific to the selected source. All three sources accept an exact `username`, a `node_id` UUID, and an RFC 3339 time range with inclusive `since` and exclusive `until`.

| Query kind | Time used for filtering and ordering | Retention |
| --- | --- | --- |
| `sessions` (default) | Time of the ocserv connect or disconnect event | 90 days from the event |
| `observations` | Stored snapshot start timestamp (reported connection time, first observation, or unknown source) | 90 days after the first snapshot reporting the session absent |
| `network` | Time of the conntrack destroy event. Flow start is returned separately. Accepts an additional exact `destination_ip` filter. | 30 days from the event |

In node sessions and VPN audit `observations`, `start_estimated: false` means
`connected_at` is a reported connection time; `true` means it is the Agent's
first observation. Live session telemetry must send the flag explicitly.
Unknown rows omit `start_estimated` and must not be used to calculate connection
duration. Audit filtering and pagination still use the stored start timestamp.

Results are newest first. The API defaults to 100 rows. Set `page_size` from 1 to 200 and pass `page.next_cursor` as `cursor` with the same filters for the next page. The Web console searches workspace nodes by name or ID using the paginated Nodes API and retains the selected node across searches. JSON export reads cursor pages for the submitted filters, not only the visible rows, with progress and cancellation. Exports are limited to 10,000 records and 16 MiB of JSON; exceeding either limit produces an explicit error and no file, never a partial download. The export follows the live query; it does not lock a point-in-time snapshot. Byte counters are decimal strings to preserve precision. Maintenance removes expired records in bounded batches. Management events use their own hash chain, verification endpoint and compaction policy.

### Telemetry upgrade and recovery

Schema setup and upgrades must run through PostgreSQL's owner-only
initialization path. A Controller binary rollback ([Rollback](../operations/production-deployment.md#rollback))
provides no cross-version schema compatibility (see
[Database and recovery matrix](#database-and-recovery-matrix)).

During [recovery](../operations/incident-recovery.md#database-recovery), stop
affected writers and preserve telemetry history, quarantine records, ingestion
cursors, and node trust state. Resolve the underlying fault before resuming
ingestion, and never wipe stored evidence to make an older binary start.

## Users, groups and policy

### Desired and observed state

VPN users and groups are scoped to an individual node. The control plane persists desired state and accepts mutations as asynchronous operations. It tracks Agent observations separately. API clients should render the returned convergence status and never treat `202 Accepted` as proof that the change has already taken effect on the node.

Every mutation requires an `Idempotency-Key`, the expected desired version in `If-Match` or the request body, and a reason string. `revision-0` is valid only when creating a brand-new user or group.

A new mutation of the same kind can supersede an earlier command for the same resource only while that earlier command is still `queued` and holds no node command lease. A group apply can replace a queued group apply, a password rotation a queued password rotation, a disable a queued disable, and an enable a queued enable. Create never supersedes.

The API rejects the request with `409 desired-revision-pending` if a different mutation kind is queued, or if the current revision is already dispatched, accepted, running, unknown, or superseded. Once a revision ends in a failed, expired, rolled-back, or safely rejected state, only a replacement of the same kind is permitted. Submitting a different kind returns `409 desired-revision-recovery-required`. The service never merges distinct mutation kinds, because a later command does not carry the earlier command's password ciphertext or lock intent.

Password endpoints accept only a versioned `SealedSecretV1` envelope carrying the `user_password` purpose, the enrolled user-password key ID, and an RSA-OAEP-SHA256 ciphertext; plaintext passwords and legacy untyped ciphertext fields are rejected. PKCS#12 export passwords use a separate enrolled key pair and the `certificate_p12_password` purpose, so ciphertexts cannot be replayed across the two workflows. On the node, privd keeps both private keys root-only and verifies the signed, typed command envelope before choosing the decryption key.

To apply a password change, the root adapter decrypts the ciphertext with fixed `openssl` arguments and updates a same-directory staging copy of `/etc/ocserv/ocpasswd` using the fixed `ocpasswd` binary. User creation requires the target username to be absent from the authoritative file. Password rotation requires the record to exist already. The adapter preserves existing group memberships and lock markers, then fsyncs and atomically renames the staging file into place.

Each child process runs under a five-second timeout within an overall 20-second RPC budget. Cancellation-safe cleanup deletes the invocation's uniquely named staging file, and privd purges only recognized stale staging filenames at startup before accepting RPCs. Any conflict, timeout, cancellation, or child-process error leaves `/etc/ocserv/ocpasswd` untouched. Password material or hashes never appear in API responses, telemetry observations, audit events, logs, or traces.

Under plain authentication, `/etc/ocserv/ocpasswd` stores group memberships in the second colon-delimited field of each user line. Applying a group updates that field across every affected user record while preserving password hashes and lock markers, and commits through an fsynced same-directory atomic rename. `privd` reads that file once per user/group snapshot and returns both lists to the Agent over local IPC; there is no sidecar file. Usernames, group names, and member identifiers must match the ASCII regular expression `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`. This prevents callers from injecting file paths or executable arguments.

Per-node capacity is capped at 384 managed users, 384 managed groups, 384 authoritative users, 384 authoritative groups, 384 members per group, and 384 total non-sentinel user-to-group memberships. During convergence, telemetry may report up to 768 groups when empty managed-group tombstones coexist with a disjoint set of authoritative groups. The state API can return up to 1,536 unioned desired and observed records when managed and authoritative names are completely disjoint. These bounds keep a full authoritative snapshot, its tombstones, and a maximum-size group replacement inside the fixed 384 KiB local RPC frame and 512 KiB telemetry batch.

When the Controller has a fresh, complete node snapshot, the API counts the union of desired and observed users and rejects any user creation that would push the node past 384 users. It also rejects oversized group replacements or new managed groups above the limit before creating an operation. An older Controller that dispatches an oversized payload receives a terminal payload rejection instead of leaving the command in an unknown state.

On the node, the root adapter enforces the bound on its own. It refuses to create a user against a full `/etc/ocserv/ocpasswd` before decrypting the password or running `ocpasswd`, and reparses every staged file before recording recovery evidence or renaming the file over the authoritative path.

Nodes whose existing `/etc/ocserv/ocpasswd` exceeds the snapshot bound must trim their local accounts before enrolling. The Agent refuses to send partial snapshots that could make omitted users appear deleted.

Automatic drift repair is disabled. The privd daemon keeps a bounded, root-only desired-effect store at `/var/lib/ocservia-privd/desired-effects.sqlite3`, authenticated with a dedicated mode `0600` HMAC key and a verified store identity. The `desired_effects` table stores one row per `(mutation_kind, resource_key)` (overwriting the previous row in place when a newer revision is written) up to a hard cap of 65,536 rows, without automatic garbage collection of applied rows. Each row binds the command ID, idempotency key, canonical semantic payload hash, revision, expiration timestamp, and authenticated before and after snapshots of the affected `/etc/ocserv/ocpasswd` records, without storing cleartext passwords or password hashes. Unresolved `prepared` evidence is kept indefinitely until reconciled; TTL-based expiry pruning applies only to `authorized_effects` receipts in the separate authorization ledger.

The privd daemon commits a `prepared` record before the atomic rename and promotes it to `applied` right afterward. Before running any subsequent `/etc/ocserv/ocpasswd` mutation, privd reconciles every authenticated prepared record against the current file on disk:

- If the file matches the recorded after-state, the record is promoted to applied.
- If the file still matches the before-state, unrelated mutations are blocked.
- Any other file state fails closed.

Recovery queries return `APPLIED_EXACT`, `SUPERSEDED_BY_NEWER_REVISION`, `ABSENT`, or `UNKNOWN`. Returning `ABSENT` requires an intact, authenticated prepared record whose before-state still matches the live file. A missing row, older snapshot, deleted SQLite file, missing store identity, or modified file always resolves to `UNKNOWN` and never authorizes a retry. Once a newer revision of the same mutation kind is accepted, older payloads become permanently ineligible for retry.

Always back up and restore `/var/lib/ocservia-privd/desired-effects.sqlite3` and its HMAC key together. Losing either one leaves in-flight unknown operations requiring manual operator reconciliation, and automatic replay is never permitted.

The Agent atomically records each reconciled command result in its own SQLite journal, alongside the last applied desired revision for the affected user or group. It then includes that revision in its hash-free telemetry snapshots. Resource convergence requires both that reported applied revision and the public state fingerprint to match desired state. A node that is offline with queued commands keeps its resources in `offline_pending`, including password rotations whose public fingerprint does not change on apply. Operators should inspect the linked Operation before deciding whether to submit a replacement revision.

### Quota and expiry

- Session samples can mark either traffic direction missing. Current sessions and snapshot history store missing counters as NULL. A missing direction does not reset its accounting cursor. When occtl supplies no connection time, the Agent marks its first observation as estimated; a new estimated cursor establishes a baseline instead of charging an unverified lifetime total. Older snapshots may not distinguish a missing reading from a measured zero.
- Only a session present in the preceding complete snapshot can inherit its cursor. The Agent prefers occtl's Unix connection time to minute-resolution text and reports the non-secret `Full session` identifier when available. A changed generation, owner, VPN address or host boot distinguishes a reused numeric ID. The first-seen clock can change across an Agent restart without starting a new VPN session. A measured reset, including a fall to zero, starts a new counter epoch; a missing reading never does.
- Policy `observed_at` covers the selected direction(s) in the current period. Combined usage has no timestamp until both directions have evidence; afterwards it uses the older of the two last observations. A measured lower bound can establish that the quota was exceeded even without complete coverage. A new month with no usage still starts at zero for monthly reset; a partially measured current-month row does not prove the user is below quota.

Traffic quotas are expressed in integer bytes up to JavaScript's maximum safe integer (`9007199254740991`). Each policy tracks receive, transmit, or combined bytes over either a UTC calendar month (resetting at `00:00:00Z` on the first of the month) or the account's lifetime; `none` policies always carry a zero byte limit. Account expiration must be an RFC 3339 whole-second UTC timestamp ending in `Z` (zero nanoseconds; timestamps with fractional seconds are rejected without automatic truncation). This way operators and background schedulers evaluate the exact same cutoff.

As session telemetry arrives, the Controller converts monotonic per-session byte counters into durable monthly and lifetime usage totals. Duplicate or replayed telemetry batches add zero bytes, and observations older than the stored session cursor are dropped. When a newer observation reports a lower byte count than the cursor (for example after a session or counter reset), the ingestion path starts a new counter epoch and adds the new reading directly instead of guessing what happened in the gap.

Policy enforcement runs in the scheduler in a reentrant scan loop, so restarting the scheduler resumes the scan with deterministic idempotency keys. After rechecking a candidate under the node and desired user locks, the scheduler commits the policy execution record, desired state, typed operation, outbox, and audit together. No node calls run in that transaction. For unfinished records from earlier releases, only an exact scheduler intent for the preceding user version can prove an old operation committed. A matching record can be repaired without submitting another command. Uncertain command outcomes follow the normal unknown reconciliation path.

At the start of a new UTC calendar month, the scheduler re-enables a user through a deterministic enable operation only if all of the following hold:

- The user's policy is monthly and unexpired.
- An earlier month's quota enforcement under the same policy version disabled the account, and the user is still at that disabled desired version.
- Current-month usage is below the limit.

Accounts that have expired or were disabled by an administrator or another policy revision stay disabled. Every scheduler pass emits a `user_operations.scheduler.run` trace span and structured completion log entry (and `alert_kind=user_operations.scheduler_failed` on failure), coordinated with [Controller assembly and roles](../architecture.md#controller-assembly-and-roles) and [`scheduler.go`](../../control-plane/internal/platform/app/scheduler.go).

### User and group recovery

Before intervening manually, stop the scheduler and pause affected API writes, then reconcile any active node commands. Rolling back user or group state is always a forward desired-state mutation. Submit the prior group membership list, or issue an explicit enable or disable against the current resource revision (enable and disable toggle only the lock marker in `/etc/ocserv/ocpasswd` without touching the password hash or group column). Keep all desired and observed state rows, Agent journals, privd desired-effect records, and policy, usage, and enforcement history intact. Recover from incompatible database state as described in [Database and recovery matrix](#database-and-recovery-matrix).

## Identity, authorization and audit

Controller startup validates the authenticated audit checkpoint and its trailing
events. A workspace without a trusted checkpoint is verified from genesis and
anchored. Explicit audit verification still scans the full chain.

Production API access uses local single-administrator authentication. Every production configuration requires a 32-byte session encryption key, a 32-byte audit checkpoint key, and an independent 32-byte audit event authentication key paired with a stable key ID. Browsers receive only Secure, HttpOnly, SameSite session cookies, and credentials are never written to browser storage.

See [production authentication](../operations/authentication.md#configuration-and-secrets) for deployment examples, secret mounts, the authentication and audit environment variables, first-admin bootstrap, and login workflows. Symmetric keys are encoded as 64 lowercase hexadecimal characters. The audit event key file must be a process-owned, single-link regular file with mode `0400` or `0600` beneath root-owned or process-owned non-writable parent directories. Production startup aborts if any required session or audit key is missing. Raw audit event key environment values are rejected in production and permitted only inside the repository's development and test fixtures. The same login flow is used in [local development](../architecture.md#local-development).

The binding in `local_auth_bootstrap` authorizes one administrator within the management workspace. [Route-level authorization](#authorization-and-error-mapping) and transaction-time validation of the active identity, session, and bound workspace are separate boundaries. Configuration revisions, exact command hashes, idempotency, node ownership fences, and root-signed receipts still protect execution.

Audit intent records commit in the same transaction as the business write, and terminal Agent command results append a separate follow-up audit event. Every newly inserted audit row authenticates its canonical event hash with a domain-separated application HMAC, while signed checkpoints use a separate key. Audit identities, original hashes and MACs, and checkpoints are immutable, and ordinary UPDATE, DELETE, and TRUNCATE statements are denied at the database level. If an audit insert fails, the enclosing business transaction rolls back.

A bounded retention job can clear aged reason strings and before/after detail summaries through a narrow database routine after verifying each row's original hash and MAC. Compaction re-authenticates the retained columns and original proof under the dedicated `ocservia/audit-detail-compaction/v1` MAC domain without altering hash-chain links or checkpoint digests. The audit verification endpoint validates both original and compaction MACs alongside the hash chain and latest checkpoint, reporting `compacted_events` so operators can distinguish verified compacted records from full-detail rows. Legacy unsigned rows and their transition anchor are never compacted. Chain hashing uses the persisted microsecond timestamp, and JSON summaries are parsed into their logical representation before canonicalization so writers and readers produce identical digests regardless of whitespace around a top-level JSON `null`. Historical v1 float64 numeric rounding stays intact instead of being re-signed. Appending an audit event acquires the per-workspace transaction lock, while verification reads run at repeatable-read isolation.

### Local authentication core

Password hashes live only in `local_credentials`, keyed by `identity_id`. Local identities set their issuer to `local` and their subject to the normalized username (trimmed, lowercased, up to 128 bytes, starting with an ASCII letter or digit and containing only ASCII letters, digits, `.`, `_`, and `-`). Bootstrap and password changes both enforce the eight-character minimum in `ValidateNewPassword` before hashing. Historical 1..1024-byte credentials continue to verify as stored. See the [Local password policy](../operations/authentication.md#local-new-password-policy).

Credential hashing uses `golang.org/x/crypto/argon2` Argon2id v19 with a 16-byte random salt, a 32-byte tag, and self-contained PHC parameter strings. New hashes are written at 19 MiB memory, two passes, and one lane in line with the [OWASP recommendation](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html#argon2id). Verification honors the stored parameters within hard resource caps (at most 64 MiB, five passes, and four lanes). Login attempts for nonexistent usernames run a dummy Argon2id verification at the current write cost to equalize timing. Before inserting a session, local login locks the bound identity and credential and rechecks disabled status and the verified credential hash.

Database-backed single-flight leases bound password verification without holding a database connection or row lock during Argon2id. Only an observed wrong password counts as a failure. Session creation and password changes fence the verified credential epoch and attempt lease; expired holders cannot create sessions or alter newer attempt state. Password changes use a separate identity-bound attempt key, so anonymous login failures cannot block a signed-in administrator's change. Operational limits and HTTP responses live in [Local account failure backoff](../operations/authentication.md#local-account-failure-backoff).

#### Attempt completion and expiry

Database faults, malformed hashes, disabled-account rejection and interrupted checks do not increment password failure counts. After observing a wrong password, completion uses a bounded context independent of client cancellation. A crash or ambiguous completion retains the lease until expiry. Admission prunes rows only after the observation window, cooldown and lease have elapsed on the database clock; full capacity rejects untracked usernames with `503` without evicting active backoff state. Database errors fail closed with `503`.

### Local initialization and lifecycle

Before bootstrapping the single local administrator, run database migrations with `--migrate-only`, provision the management workspace with `--provision-management-workspace`, and pass its explicit UUIDv7 to `--bootstrap-local-admin` (or let `install.sh --quick` run the same sequence). Follow the [operator bootstrap procedure](../operations/authentication.md#bootstrap-the-first-local-admin) for secret file mounts and one-shot CLI invocations.

The bootstrap secret reader strips at most one trailing LF (and preceding CR),
opens the descriptor nonblocking and requires a process-owned regular file with
private permissions, no final symlink and no hard links. The password must
satisfy the shared policy; there are no default credentials, plaintext password
environment values or password CLI flags.

The explicit bootstrap command creates one local identity, its Argon2id
credential, the sole identity-to-workspace binding (`local_auth_bootstrap`),
and an audit event in one transaction, then exits
without starting listeners or workers. Missing workspaces or failed writes roll
everything back. Concurrent or repeated bootstrap fails closed. Normal startup
never reads bootstrap passwords or reconciles credentials from disk. Do not
clear the binding or reopen bootstrap to recover an account.

Self-service password rotation via `POST /api/v1/auth/change-password` requires a valid local session for the caller's own identity and an exact trusted `Origin` header; strict JSON decoding rejects any request body that includes a target identity or workspace field. Failed current-password checks share the login backoff tracker, and new passwords must pass the standard password policy. Inside the transaction, the service locks the identity row, rechecks disabled status, session validity, and the verified credential hash (the credential epoch), fences the attempt lease, writes the new password hash, revokes all sessions for that identity, and appends the audit event so the caller must log in again. Development principals cannot hold local credentials. There are no `/local-users` or `/role-bindings` management routes, and self-registration and MFA are unsupported. If the administrator loses access, follow [Lost Local administration authority](../operations/incident-recovery.md#lost-local-administration-authority).

The interactive `controller.sh reset-local-admin` command resolves the original local administrator from the protected bootstrap record. One transaction replaces the credential, clears its attempt state, revokes sessions, and appends `local_user.reset-password`. The new random password is written to the interactive terminal after commit. The bootstrap record continues to enforce one-shot initialization.

### Single Admin authorization boundary

Only the local administrator bound to the management workspace can authenticate
in production. Historical emergency credentials cannot authenticate; see
[Authentication cutover](../operations/authentication.md#upgrading-an-existing-installation).
UI visibility never authorizes a write.

The security model separates human authorization from machine attestation:
an authenticated administrator authorizes management or issues a bounded installation
token; machines then prove their endpoint and root key possession. Automatic
activation must not let the Agent process register a self-selected privd key.

### Web sessions and workspaces

These rules bind the Web console to the backend contracts above. Handwritten modules under `web/src/api` use `openapi-fetch` with the types generated by `openapi-typescript` and hold no UI state: they never instantiate authentication stores, choose a workspace, trigger router navigation, or classify terminal operation states.

Session handling:

- `api/transport.ts` configures `openapi-fetch` with the `/api/v1` base URL and `same-origin` credentials. A 401 notifies the session coordinator (`shared/session.ts`, `redirectToLogin`) and does not retry. Login handles its own errors; the password-change endpoint distinguishes a rejected current password from an expired session. The coordinator owns the unauthenticated redirect guard and the saved post-login return path.
- Post-login return paths are validated as internal console routes and consumed at most once. The login return path is stored in `sessionStorage` on a best-effort basis: if storage is unavailable or throws, the console proceeds without a saved return path and never blocks login or navigation.
- `api/workspace.ts` coalesces and caches `GET /api/v1/auth/session`, which returns `username` and one `workspace` object without credentials or a session ID. The same helper rechecks the session on event-stream errors and clears the cache on return to login. The console uses the workspace for display and explicit payload fields such as installation-token creation; the Controller resolves scope for normal collection, object, and production event-stream requests.
- Certificate artifact downloads authenticate with their one-time grant token and the same-origin session cookie, without a workspace header. SSE stream URLs never carry bearer tokens in query parameters.

Unconfirmed operations:

- The client never adds automatic mutation retries and never resends a mutation whose response was lost. This covers rollout creation and resume and every node workflow request.
- Closing a workflow dialog aborts its in-flight reads and polling loops and resets its transient form state, while leaving an already-sent mutation request running. If an accepted operation or plan ID arrives after the dialog closes, the shared receipt and ticket helpers in `features/node-workflow.ts` record it, so reopening the workflow waits for the in-flight request to settle and reloads authorized server state. Node operation tracking is scoped to the authenticated workspace and originating node and continues across route changes.
- ConfigPlan workflows capture only a known, nonnegative JavaScript-safe configuration revision from the node detail response. They never substitute node version and never rebase or automatically retry a stale revision.
- For a standalone node operation, an `unknown` state renders as a warning while the console keeps polling for convergence. For an Agent upgrade or rollout node item, `unknown` is treated as a terminal failure.
- `effective_actions` on node detail responses is advisory UI guidance. Every write endpoint enforces its own server-side authorization and domain validation on submission.

Certificate and P12 receipt limits:

- One-time certificate download grants stay in memory only, scoped to the active workspace, node, and certificate ID and bounded by their expiration timestamp. Grant tokens are never written to persistent storage, so a full page reload, tab close, or second browser tab cannot recover the secret. A download triggered right before closing the dialog still runs to completion.
- Stored certificate operation receipts are restored only when the receipt's resource ID matches the selected certificate. Switching to another certificate or viewing a node with no active certificate does not fetch or display the older receipt's operation.
- Plaintext user passwords never enter receipts, URLs, logs, analytics, or browser storage (see [Sealing contract](#sealing-contract)).

## HTTP contracts

Management audit reads support workspace-scoped text and result filters and descending cursor pagination. An operations list filtered to active work uses the same states as the summary; node names and command metadata belong to the listed operation and do not require per-row requests.
[`openapi/openapi.yaml`](../../openapi/openapi.yaml) lists the endpoints, fields, and schemas. This section holds the observable HTTP rules OpenAPI cannot express. Internal Go package layout, handler organization, and helper names are implementation details and may be refactored freely as long as runtime authorization checks, domain transactions, and external HTTP behavior stay intact.

### Request pipeline

Requests enforce observability, request-context propagation, body-size limiting, timeouts, in-flight request tracking, and error mapping before dispatching into route handlers. Every `/api/` response defaults to `Cache-Control: no-store`; a handler that sets its own policy overrides it, as the event streams do with `no-cache`. Standard HTTP endpoints run under a request timeout. SSE streams bypass the request timeout while still remaining tracked for graceful teardown. On shutdown, the server closes SSE admission and hubs, initiates HTTP server shutdown, closes active connections once the deadline expires, and waits for in-flight inner handlers to drain. The HTTP layer never takes ownership of closing the shared database pool or domain services. Request contexts propagate caller cancellation and deadlines all the way into domain services.

### Methods and dispatch

Production method metadata comes directly from registered HTTP routes. Duplicate method declarations, unsupported or overlapping route patterns, and mux conflicts panic at startup. Once construction finishes, the routing rules are read-only and isolated per Server.

Route patterns declare an explicit HTTP method, a hostless path, literal path segments, and full-segment `{name}` wildcards; subtree patterns, remainder wildcards, `{$}`, partially embedded parameters, percent-escaped literals, dot segments, and structurally equivalent routes differing only by parameter name are rejected. Routes sharing an identical path shape may register different HTTP methods while keeping separate authorization guards per method.

Derived route lookup runs ahead of action-path compatibility method denials. Action-dependent paths for session, IP-ban, user, certificate, SecretRef, and operation-detail routes cannot override method denials derived for `summary` or `queue-metrics`.

Static routes match the full path string directly. Parameterized routes match over `URL.Path` without extra URL decoding or path normalization. Registering GET never implicitly enables HEAD. Unknown paths normally return a Problem 404, though certain trailing-slash URLs hit plain-text 404 and doubled leading slashes can return a 307 redirect. Any routing change must preserve authentication and error ordering along with those path-handling differences. [`control-plane/internal/api/routes_baseline_test.go`](../../control-plane/internal/api/routes_baseline_test.go) (`TestOpenAPIRouteConformance`) verifies bidirectional OpenAPI route/method coverage, unauthenticated 401 fail-closed enforcement, 405 `Allow` responses, and health/version endpoints without locking internal Go handler names or historical route counts.

### Authorization and error mapping

Every authenticated API route verifies the caller's session, enforces Origin verification on cookie-authenticated writes, and establishes the management workspace from the persisted binding. A client workspace hint can assert but never select that scope. Object ownership is checked at the route boundary where required, otherwise on the resource loaded by the domain. Domain services keep transaction-time session, identity, and workspace checks intact.

Strict JSON decoding enforces media-type, UTF-8, unknown-field rejection, rejection of exactly repeated object member names, single-value bodies, and the shared request body size limit; a body over that limit returns `413 request-too-large`. Route authorization returns 403 for a mismatched workspace assertion whether or not the workspace exists. Missing and out-of-scope resources return 404, so the status never confirms that an out-of-scope resource exists. A workspace or resource lookup that fails returns `503 database-unavailable` rather than a denial.

### ConfigPlan requests

Both Create and Apply trim the `Idempotency-Key` header and return the standard missing-key Problem when the header is blank.

Validation order differs slightly by action. Create checks service availability before parsing the node ID. Apply validates the plan ID, trimmed idempotency key, and JSON body before invoking the domain service. If the backing service is disabled, the request fails at that existing validation step after passing outer authentication, Origin verification, and resource authorization. Create responds with a Plan, and Apply responds with an Operation along with its Location and replay headers. A 202 response confirms that the Controller committed the intent to its database; Agent execution on the node remains asynchronous.

When a candidate configuration references secrets, the API checks each secret's owner against the established workspace (in development, against the optional workspace hint). Plans without secret references do not require the Certificates service to be enabled. Referencing a secret when the Certificates dependency is unconfigured returns 503, and any secret lookup, workspace mismatch, or authorization failure returns 403 before Create runs. Inside the domain transaction, the service still revalidates stored configuration state, expected version, and node ownership.

A node's `config_revision` is read from `node_config_state.revision`, which tracks configuration state separately from `nodes.version` and `desired_revision`. If no row exists yet, the revision is reported as zero. Database read errors fail the request. The OpenAPI schema leaves the field optional so clients can tolerate older servers.

Replaying an Apply request for the same Plan and workspace idempotency key reuses the already-committed desired revision and the original command's `expected_version`. A new idempotency key evaluates against live node state. Full intent comparison, revision locking, and resource authorization all occur inside the domain transaction.

### User policy

User policy reads and writes (`GET` and `PUT /api/v1/nodes/{node_id}/users/{username}/policy`) run behind `requireOperationAuth`, resolving the node's workspace and returning `404` when missing or unauthorized. Writes validate the idempotency key before decoding JSON, require RFC3339 timestamps with trailing `Z` and whole-second precision, preserve `expected_version` from the request body, trim the reason string, and return `200` with `ETag` revision and replay headers. Idempotent replays read and return the current policy record. Unconfigured service capabilities fail closed after the outer authentication and route guard.

### Upgrade requests

The Operations service owns trusted upgrade target preparation. Request syntax validation precedes node lookup, architecture resolution and release catalog lookup. Unknown architecture fails closed. Single-node upgrades may queue work for an offline node, while rollout admission requires readiness.

Idempotent replay still prepares the target and checks current authorization. If the node has already reached the target, it returns `target-not-newer`. Version checks, node capabilities, current session authority and active-upgrade guards remain inside the domain transaction.

### Event streams

SSE requires explicit, valid configuration at startup; invalid settings fail server construction. The platform hub does not support runtime reconfiguration or per-request construction.

Production defaults cap streams at 128 globally (`OCSERV_SSE_GLOBAL_LIMIT`), 8 for the bootstrap administrator (`OCSERV_SSE_IDENTITY_LIMIT`), and 4 per session (`OCSERV_SSE_SESSION_LIMIT`), with at most 64 active watchers (`OCSERV_SSE_WATCHER_LIMIT`) and a 128-event queue per subscriber. Admission runs before SSE headers are written: exceeding the administrator or session limit returns 429, exhausting the global or watcher limit returns 503, and both include `Retry-After`. The workspace and resource settings are retired; if a custom deployment relied on either for a lower platform-stream cap, set the administrator limit to that lower value and keep the session limit at or below it.

`GET /api/v1/events/stream?after=latest` (also the default without a cursor) starts strictly after the committed platform event high-water. `Last-Event-ID` takes precedence over `after`; an explicit retained event ID resumes exclusively after that event. If the cursor is expired or outside the authorized scope, the server returns `400` (`invalid-cursor`). Reconnect at `latest` and rebuild state from REST after the stream opens. The Console refreshes REST snapshots on stream open and keeps polling when the stream is unavailable.

A shared watcher polls the durable event table and fans out through bounded queues; a lagging reconnect does not rewind other subscribers. The watcher uses numeric positions after admission, so deleting a cursor row cannot stall its next poll. Watchers back off on database errors and readiness fails while a watcher is recovering. If a queue fills up, the server disconnects that subscriber without blocking peers. The watcher stops when its last subscriber leaves. Sessions are revalidated every 30 seconds by default, and streams close at session expiry or the configured hard limit (30 minutes by default), whichever comes first.

## Database

The Controller is a modular Go binary backed by a single PostgreSQL 18.x relational database (deployment: `bundled` or `external`). `OCSERV_DATABASE_BACKEND` has been removed, non-PostgreSQL DSNs fail startup immediately without fallback, and unverified cross-engine automatic migration is unsupported. For production database admission and deployment-profile protection rules, consult [Database support](../operations/production-deployment.md#database-support).

Database migrations run in a separate one-shot process invoked with `--migrate-only`. The process uses an owner connection in `OCSERV_DATABASE_URL` and names the unprivileged runtime account in `OCSERV_RUNTIME_DATABASE_ROLE`. The long-running control plane receives only the runtime role credentials. During the one-shot run, the migrator applies schema changes, verifies audit event authentication, and only then grants ordinary data access to the runtime role, so a failed migration never reaches the grant step. A PostgreSQL session advisory lock serializes schema changes. At runtime, the service has read and append access to audit events, plus authenticated compaction of aged detail through dedicated database routines. PostgreSQL grants `SELECT`, `INSERT`, and a column-level `UPDATE(event_hash)` needed by locking reads, while immutable triggers block any actual row modification.

### Version admission

The lowest embedded Goose migration is the baseline and the highest is the
head. Before Goose can write, the owner checks `public.goose_db_version` under
the migration lock. It allows initialization on a fresh database, including one
where Goose created only its applied version `0` and no application objects.
A database with applied migrations must have a complete prefix of the embedded
migration list starting at the baseline. The latest journal row by ID determines
each version's applied state. The owner rejects missing or invalid history,
versions outside the supported range, and unexpected versions or rollbacks in
that range. Retained history below the baseline is allowed once the database
has reached the baseline. Goose applies only the pending forward migrations.
Each successful owner run provisions the UTC telemetry partition window.

Controller startup reads the journal under the runtime role and requires the
same history rules and the exact embedded head. It also verifies audit
authenticity and checks telemetry objects and runtime privileges. The
`/readyz` endpoint checks core database reads and event-stream health.

### Rolling baseline

- During the RC phase, maintain a single complete numbered `NNNN_baseline.sql`.
  The first consolidation uses the previous migration head plus one. Changes
  to an undeployed baseline can keep its number; schema changes to a published
  RC baseline require a higher number. Freeze the final RC baseline for
  `v2.0.0`, keeping its number if the schema is unchanged.
- Stable releases append forward-only SQL migrations. Published migrations
  remain immutable until their interval is retired as a whole. Direct upgrades
  support the latest Patch of the current and previous Minor lines. Major
  releases govern long-term compatibility. Patch releases may add necessary
  database fixes but may not roll the baseline or narrow the upgrade window.
- Roll the baseline only at a Minor or Major release boundary, when it removes
  meaningful migration history and older versions have left the direct upgrade
  window. Use the highest already-applied version in the consolidated interval.
  Preserve that version's final schema and initialization behavior so a database
  already at that version skips the full initialization SQL. Retain retired
  SQL in Git and historical release assets.
- Keep a single schema migration lineage. Older Minor branches normally add no
  independent schema changes. Before an exceptional security fix, resolve
  numbering and forward compatibility; never assign different schemas the same
  migration number.

### Upgrade checkpoint

The consolidated RC baseline requires a fresh PostgreSQL 18 database; in-place
upgrades from earlier RC schemas or pre-v2 databases are unsupported. Preserve
the old database for recovery. After stable release, bring a database below
the supported baseline forward using the applicable historical Controller
releases and their installation assets, then run the target owner migrator.
The current release does not carry the retired migration chain. If no supported
checkpoint applies, preserve the original database and follow
[database recovery](../operations/incident-recovery.md#database-recovery).
Never clear database objects or edit Goose records to force admission.

### Transactions and stores

Business services own a `postgres.Tx` and obtain their concrete stores from that transaction. PostgreSQL implements business locks with transaction advisory locks. A commit acknowledgement error leaves the transaction outcome unknown, so callers must not blindly replay writes.

Within a single business operation, use the same transaction for all participating stores, including audit and outbox writes. Domains pass the pgx isolation constants to the transaction helpers; driver calls stay inside the PostgreSQL boundary. `postgres.Within` provides bounded cleanup and does not retry. For database-only claim, completion, reaping, and lease work, use the opt-in `postgres.WithinRetry` helper, which makes at most three attempts and retries only when the transaction was a deadlock victim or hit a serialization failure with an acknowledged rollback. Connection loss, lock timeouts, ordinary constraint errors, and unknown commit outcomes return without retry. Callbacks passed to `postgres.WithinRetry` must never perform transport calls or other external mutations. The PostgreSQL boundary translates driver errors into shared categories such as `database.ErrDeadlock` and `database.ErrSerialization`.

Node connection ownership is scoped to the node ID, connection ID and monotonic epoch. Replacing a connection advances the epoch, and releasing it marks that exact binding inactive. Outbox and job claim leases retain their own independent deadlines.

UUIDs and logical timestamps cross the store boundary as typed Go values and are stored in native PostgreSQL `uuid` and `timestamptz` columns. Always check the owning store and appended migration instead of guessing a column's representation from its name. For a concrete workspace preparation example, see [database preparation](../operations/authentication.md#database-preparation).

### Database and recovery matrix

Binary rollback never reverses schema changes; the repository provides no down migrations. If the older binary cannot read current state, use a forward fix or an isolated restore through [database recovery](../operations/incident-recovery.md#database-recovery), including [schema provenance verification](../operations/incident-recovery.md#schema-provenance-after-restore). Preserve Goose history and node journals. Deployment support lives in [Database support](../operations/production-deployment.md#database-support), and automated coverage in [Release policy](../development/release-checks.md#release-policy).

## Certificates and Signer

### Certificate lifecycle and CSR attestation

Managed nodes generate certificate private keys locally and never expose them to the control plane. The Controller receives a signed CSR and public-key digest. It forwards the CSR to a configured external PKI signer after validating the administrator-authorized, content-bound operation.

The Controller stores no CA private key or node private key, and a CSR self-signature alone does not prove privileged execution on the node. A request enters `csr_ready` only after the Controller verifies a root privd receipt that binds the certificate ID, CSR and public-key digests, node, command, operation, idempotency key, and `effect_sequence`. Right before calling the external signer, the Controller locks the certificate row and rechecks the exact CSR digest, receipt-bound request and version, node, persisted authorization binding, and non-revoked key state. P12 export and certificate-key revocation enforce the same terminal-result attestation rule.

Managed-node certificates and secret sealing are distinct from the Controller's own HTTPS listener certificate (configured via manual files or ACME in Integrated mode), which the Signer does not issue or serve.

The upstream service must treat signing and revocation as idempotent by certificate ID and support node-targeted secret sealing. The TLS CA bundle authenticates the HTTPS connection only and confers no authority to sign client certificates. See [Signer and certificate materials](../operations/production-deployment.md#signer-and-certificate-materials) for the client variables, file paths, permissions, and runtime settings.

When the signer is unreachable, certificate issuance transitions to `signer_unavailable` (which can be resumed by retrying the same persisted operation) and revocation transitions to `revocation_unknown` (which a retry may submit again). Both paths return a service-unavailable problem response without marking the operation successful.

Certificates with a validity period of 60 days or more enter `expiring` 30 days before `not_after`, while shorter-lived certificates enter `expiring` when 25% of their validity period remains; transitioning from `issued` to `expiring` triggers a high-severity alert without incrementing the certificate version. Revocation calls the external signer idempotently first and, once that succeeds, releases the node operation to remove only the UUID-derived node-local key. In the control plane, secret provider records store only the provider name, opaque key path, version, and lifecycle state while the secret values themselves stay in the external provider. Rotating a secret records the new external version and appends an authenticated audit event without copying the secret value into the Controller.

### P12 export and single-use download

When exporting a P12 bundle, the Controller generates a fresh random password and an independent random artifact token. It returns both only in the initial HTTP response and never stores them in the Controller database. The password is sealed to the node's dedicated P12-password public key, which cannot be decrypted by the separate user-password key. On the node, privd decrypts the typed secret locally, writes an encrypted UUID-addressed artifact into its fixed root-owned spool, and records the certificate and version, operation, digest, byte size, expiry, and state in its authenticated effect store. The root mapping enters `prepared` before any staging file is created and advances to `available` only after the final artifact is published, so certificate revocation can clean up both interrupted staging files and completed artifacts.

Downloading an exported P12 bundle requires standard node authorization, the separate `X-Artifact-Token` header, and a short-lived Controller-signed `ArtifactGrantV1` bound to the node, artifact, certificate and version, operation, requester, purpose, maximum size, and unique grant ID. Both the Agent and privd verify the grant. Only one grant may lease an artifact at a time, and an interrupted lease remains locked until its bounded expiry elapses. `FetchArtifact` transfers the bounded artifact in a single request-response exchange (`ArtifactPayload`, at most 256 KiB).

Fetching the payload does not itself consume the artifact. Once the Controller receives the complete payload and verifies its size and digest, it sends a separate `ConsumeArtifact` finalize request carrying the same signed grant to the Agent and privd, which durably marks the grant consumed and deletes the local P12 file. Consumed grants cannot be used to fetch the artifact again. An exact finalize retry may still acknowledge the already-consumed root record without reopening the file or repeating deletion, so a dropped network response never strands the Controller lease.

Revoking a certificate invalidates all outstanding grants and deletes any mapped P12 and staging files. Time-based cleanup remains solely as crash recovery for expired or orphaned files.

### Signer custody and idempotency

The production Signer is a standalone Go module and process operating within the [Integrated custody boundary](../architecture.md#certificates-secrets-and-signer) for node certificates and secret sealing; it does not sign Controller commands, and the Python business signer in the repository exists only as a test fixture.

Key custody and permissions are partitioned across four roles:

- The offline root CA private key is never mounted into the Signer container; Quick install exports it in encrypted form for operator custody.
- Signer holds only the online issuing intermediate key, its own HTTPS private key, and the bbolt ledger containing issued certificates, node sealing-key bindings, and the audit log. It never receives Controller database credentials.
- The Controller holds no CA private key or node key, authenticating to Signer through `certificates.HTTPSigner` using a shared Bearer token and the public HTTPS CA bundle.
- Each managed node keeps its certificate private key and its two sealing private keys (`user_password` and `certificate_p12_password`) restricted to root, exporting only public key material so Signer can seal secrets to those imported public keys.

On the write path, the Controller validates operation authorization and the privd receipt before sending an authenticated HTTPS `POST /sign` or `/sign/revoke` request, and Signer commits the change to its bbolt ledger before replying. Recovery across the two services is coupled: restoring the Signer ledger without the matching issuer CA, or without reconciling Controller certificate state and all subsequent issuances, revocations, key imports, and key disables, leaves the deployment inconsistent (see [Signer backup and restore](../operations/incident-recovery.md#signer-backup-and-restore)). A committed revocation updates the ledger and subsequent CRL exports, while active VPN sessions stay connected until enforced by the verifier.

Both writes are idempotent by certificate ID. Repeating `/sign` with the same CSR returns the original issuance, and a different CSR returns `409`. Repeating `/sign/revoke` with the same serial and reason returns `204` without changing the original revocation time, a different serial or reason returns `409`, and an unknown ID returns `404`. A `204` does not say which request performed the revocation; the ledger's revocation state and the CRL are authoritative.

The server exposes four POST endpoints: `/sign`, `/sign/revoke`, `/sign/seal`, and `/sign/public-key`. JSON request bodies are capped at 64 KiB, while raw sealing payloads are bounded to 512 bytes at ingress and further constrained by the RSA-OAEP payload limit (190 bytes for RSA-2048). Concurrency is limited to 32 in-flight business requests, with additional requests rejected as `503`. Header, read, write, and idle timeouts are fixed at 5, 10, 15, and 30 seconds, and error responses return fixed status messages without echoing request content. `GET /healthz` returns `204` while the ledger is readable, the issuer certificate has sufficient remaining lifetime, and no storage error has latched readiness off, without performing any signing operation. Recovery from a latched storage fault is in [Signer unavailable](../operations/incident-recovery.md#signer-unavailable).

Normal `serve` startup refuses to run if the ledger is absent, empty, incompatible, corrupt, owned by another user, or bound to a different issuer, and never initializes a replacement automatically, so `init` is not a way to repair lost state. At startup, the service verifies that the intermediate-and-root chain matches the intermediate private key, carries CA certificate-signing and CRL-signing key usages, and has enough remaining validity for the configured certificate lifetime; it never generates CA, node, or TLS keys of its own.

### Policy and durable effects

The `rsa-client-v1` signing policy accepts CSRs using RSA-2048, RSA-3072, or RSA-4096 keys with public exponent 65537, signed with SHA-256, SHA-384, or SHA-512 RSA or RSA-PSS, containing one CN and up to 32 DNS SANs. Both CN and DNS SAN values must be bounded printable ASCII strings free of whitespace and path separators; any non-DNS SAN or other X.509 extension is rejected. Issued certificates carry only digital-signature, key-encipherment, and `clientAuth` usages without CA privileges, are valid for 90 days by default, with a configurable lifetime of 24h to 8760h and a five-minute NotBefore offset, and are verified against the CA chain before being persisted. Subject authorization, operation binding, and privd receipt validation remain Controller responsibilities, as a CSR self-signature never establishes authorization.

Each certificate's unsigned 128-bit UUID is used directly as its positive X.509 serial number, so a single certificate ID can never receive multiple serials. Before returning a response, a single-writer bbolt transaction binds the certificate UUID, exact CSR bytes and digest, issued certificate chain, serial number, and audit record. If the process crashes before that transaction commits, no certificate is exposed externally. If a response is lost after commit, replaying the identical CSR returns the stored certificate chain, while submitting a different CSR for the same ID conflicts even after revocation.

Revocation commits the timestamp and exact reason string and rejects any later attempt that alters the serial or reason. Replaying an earlier sign request never clears a revocation or reissues the certificate.

Running `crl` reads durable revocations from the ledger and writes a signed PEM CRL to stdout with a one-hour `nextUpdate` window and the current audit revision as the CRL number. The operator steps are in [CRL refresh](../operations/incident-recovery.md#crl-refresh). The X.509 CRL reason code extension is omitted because the ledger stores free-form reason text. Receiving a `204` from `/sign/revoke` confirms only that the ledger recorded the revocation. It does not clean up node files, terminate active VPN sessions, or distribute the updated CRL, and the system exposes no public CRL endpoint or OCSP responder.

The ledger uses state format version 1 backed by bbolt (version pinned in [`signer/go.mod`](../../signer/go.mod)) with an exclusive process lock, transaction-consistent snapshots, and default synchronous commits enabled. The underlying local filesystem must honor `fsync`; network filesystems, multi-node replication, and high-availability clustering are unsupported. Four buckets organize state: `meta` (schema version, issuer SHA-256, and policy name), `issued` (certificate records keyed by UUID), `bindings` (node key mappings), and `audit` (monotonic revision log). Startup checks ledger metadata and structure. The explicit `verify` command runs the full bbolt, certificate signature, CSR binding, and key descriptor checks (and `backup` verifies metadata by default, with `--verify` enabling full verification before copying; `restore` always runs full verification before writing live state). Never edit or downgrade the ledger file by hand. Backup, restore floors, and the audit high-water mark are in [Signer backup and restore](../operations/incident-recovery.md#signer-backup-and-restore).

### Trusted public-key transfer

Signer has no automatic synchronization or in-place key rotation, and exposes no HTTP endpoint for key registration. Only a protected operator can import or disable node bindings. The steps are in [Trusted public-key transfer](../operations/production-deployment.md#trusted-public-key-transfer). The transfer enforces these rules:

- `/usr/local/bin/ocserv-sealing-export` is an OS-protected administrative CLI that authenticates directly to the database without exposing a public API. The database credential file must be a single-link regular file (mode `0400` or `0600`, 1 to 4096 bytes, owned by root or the process) at an absolute canonical path without symlinks or group- or world-writable ancestors, and is read from the verified file descriptor without a second path lookup. Inside a repeatable-read transaction using the domain stores, the command locks the node row, verifies that the node is active or offline with an active endpoint, and verifies the workspace and endpoint binding before exporting the persisted key descriptors. The OS-protected database credential remains the authority boundary. It rejects pending or revoked nodes and mismatched identities.
- The JSON carries no self-authenticating signature, so security depends on file provenance and the trusted operator transfer channel.
- The Controller export must be under 15 minutes old. `import` verifies that both files agree on identities, purposes, versions, key IDs, and DER hashes across two distinct RSA keys, then atomically commits the provenance record and audit event before you restart Signer. Repeating an identical import is a no-op. Attempting to replace an existing binding fails.
- Disabled bindings remain permanently recorded in the ledger and cannot be reactivated or overwritten, so a newly enrolled node identity requires a fresh verified import. Revoking a node in the Controller does not automatically disable Signer's offline key mapping, so always complete both Controller retirement and the Signer disable step.

### Sealing contract

During normal operation, Signer's HTTP sealing handler uses only mappings created by `import`, encrypting passwords with RSA-OAEP-SHA256 and MGF1-SHA256 (empty label, standard base64 output) without persisting or logging plaintext passwords. Responses echo `version: 1`, the exact purpose, and the key ID; missing or disabled bindings return `403`, and the two sealing purposes may never share a key or descriptor.

Requests to `/sign/seal` pass `X-Ocservia-Node-ID` and an exact `X-Ocservia-Seal-Purpose` header (`user_password` or `certificate_p12_password`). The response must echo `version: 1`, the requested purpose, the enrolled purpose-specific `key_id`, and the base64 ciphertext; the Controller rejects any response with a missing, substituted, or unregistered binding.

The authenticated `POST /sign/public-key` endpoint accepts requests containing only `node_id` and `purpose=user_password`. It reads the active durable binding created by `import` and returns the workspace, node, endpoint, version, key ID, SHA-256 fingerprint, and standard base64-encoded RSA SPKI DER under the same Bearer authentication, concurrency limits, and JSON size bounds as other Signer endpoints. Missing or disabled bindings fail even across restarts, no private key material is ever exposed, and the 15-minute freshness window enforced during `import` is not a runtime key expiration.

On the Controller, `GET /api/v1/nodes/{node_id}/user-password-sealing-key` requires an authorized workspace administrator session and queries Signer through the Controller's configured HTTPS Signer client and dedicated CA pool. Before returning the key with `Cache-Control: no-store`, the enrollment service verifies the Signer response against the current node, workspace, and endpoint state, checks that `ocserv.users.write` is active for the node, confirms that the purpose, version, key ID, and fingerprint match the enrolled record, and validates the SPKI digest, RSA modulus size, and public exponent. State or descriptor mismatches return `409`, while an unreachable Signer returns `503`. Rotating a sealing key requires completing the trusted provisioning flow; this read endpoint never imports or updates bindings.

In the Web console, the Create user and Rotate password dialogs accept a plaintext password in a secure browser context and use WebCrypto to encrypt its UTF-8 bytes with RSA-OAEP-SHA256 (MGF1-SHA256, empty label) into a version-1 `user_password` envelope, so only ciphertext is sent to the mutation API. The browser clears the form input before starting asynchronous requests and zeros temporary byte buffers upon completion, failure, or stale cancellation. Closing the dialog, switching nodes or workspaces, or unmounting the component aborts any in-flight key lookup. Plaintext passwords never enter execution receipts, Web workflow references, URLs, logs, analytics, or browser storage, and a failed submission requires the operator to type the password again. All existing mutation authorization, desired-revision, signed-command, and privd checks still apply on the backend.

## Schema sources and generation

[`openapi/openapi.yaml`](../../openapi/openapi.yaml) and the Protobuf definitions under [`proto/`](../../proto/) are the normative sources for HTTP endpoints, messages, and field tags. The schemas under `proto/` are the source of truth for the Go/`transportd` gRPC services (`TransportService`, `TrustService`) and the Agent protocol messages they carry. Running `make generate` (`scripts/generate.sh`, [`proto/buf.gen.yaml`](../../proto/buf.gen.yaml)) regenerates `control-plane/gen/proto`, `rust/crates/contracts/src/generated`, and `web/src/api/generated`; never edit files under those generated directories by hand. The local `Agent`/`privd` IPC protocol is not defined in `proto/`. It is maintained as handwritten Rust types in `rust/crates/agent-protocol`.

The local protocol reuses generated Agent message types when their fields and
semantics match, including `ArtifactConsumeRequest` and structured command
results. Artifact finalization forwards the validated request intact to privd,
which still independently checks the grant and root-owned ledger. The Rust
contracts crate owns the privileged-command classification used both to route
Agent execution and to bind privd receipts; classification grants no authority.

Published `SimulationProbe`, `SyntheticNoop` and `SyntheticEcho` payload tags
and canonical signing inputs are retained for compatibility and historical
evidence, but delivery is rejected before execution. The simulator HTTP routes,
worker, and the synthetic command creation endpoint are retired. PostgreSQL
retains operation and command IDs, terminal outcomes, audit and transport events,
and `local_slice_jobs` as historical evidence. Unfinished simulator runs that
may have been dispatched remain `unknown` and are never queued again. Agent
startup removes the synthetic effect tables
only if all effect records duplicate matching terminal journal evidence and the
counters agree; a mismatch stops startup without deleting either table.

Historical `i14-` idempotency keys and executed SQL migration receipts retain
their bytes. Browser workflow references retain the `ocservia.node-workflow.`
storage prefix, kind and ID fields; they locate server state and are never
execution receipts or authority.

Buf lints with `STANDARD` (one documented exception in [`proto/buf.yaml`](../../proto/buf.yaml)) and checks compatibility with the `FILE` policy on external [`proto/ocserv/platform/agent/v1`](../../proto/ocserv/platform/agent/v1). Private single-release IPC [`proto/ocserv/platform/transport/v1`](../../proto/ocserv/platform/transport/v1) is excluded from cross-version `buf breaking` checks so Controller and `transportd` can evolve their paired local RPC cleanly within a release. In `agent/v1`, removed published field numbers and names must be reserved, field numbers must never be reused, and every enum starts with an `UNSPECIFIED` zero value.

Standalone breaking checks (`scripts/check-breaking.sh [base-ref]`) default to `origin/main`. Generated-code verification requires a clean committed candidate and compares both staged and unstaged outputs with HEAD. See [Basic CI](../development/release-checks.md#basic-ci) for workflow selection and baselines. Passing a schema diff does not replace release-level behavioral testing.

### Approved HTTP compatibility transition

[`scripts/check-breaking.sh`](../../scripts/check-breaking.sh) applies the [six approved HTTP removals](../../openapi/approved-retirements.txt) only across its reviewed historical checkpoint, including qualifying earlier tags with the identical reviewed spec. The checkpoint-to-candidate comparison has no ignores. Other HTTP baselines use normal checks; Agent Protobuf always uses the original baseline. This exception grants no ongoing permission to remove APIs.

## Upstream adapters

Upstream provenance and review manifests are listed in [THIRD_PARTY_NOTICES](../../THIRD_PARTY_NOTICES.md). Privd serializes password and configuration mutations through its adapter lock. External tools must not modify managed files while privd runs.

### Adapter safeguards

Password and configuration publication uses unique staging files in the target directory, descriptor-relative `O_NOFOLLOW` access, ownership/mode/hardlink checks, and signed root effect records. Any in-flight staged transition is resolved before the next mutation runs, and command replay relies only on the authenticated `privd` receipt or `Agent` journal (inspecting disk files alone never synthesizes a receipt, so a crash between applying an effect and signing its receipt settles as `Unknown`).

When a child command times out or is canceled, the adapter removes `ocpasswd`'s adjacent `<staging>.tmp` file. At startup, cleanup touches only private, root-owned, single-link UUIDv7 staging files (including their `.tmp` companions) and fails closed if it encounters unsafe legacy leftovers. `privd` runs under `UMask=0077`, while [ocpasswd 1.5.0](https://gitlab.com/openconnect/ocserv/-/blob/1.5.0/src/ocpasswd/ocpasswd.c) sets `umask(066)` and creates `0600` scratch files before root ownership normalization; the `privd` Unix socket is explicitly set to `0660`, and configuration publication restores the target file's mode. A single execution deadline covers child `stdin`, process exit, and output pipes, backed by process-group termination if grandchild processes outlive the child.

Output parsers follow the tagged ocserv source and binary output where older man-page descriptions differ. Older-release test fixtures cover parser regressions without certifying full package or security acceptance, and a new ocserv point release requires explicit validation before admission. Unreleased upstream path-hardening patches are not imported; ocservia enforces its own path and identifier validation at the Controller and `privd` boundaries.
