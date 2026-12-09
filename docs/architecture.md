# Architecture

ocservia is a central control plane for OpenConnect (ocserv) VPN gateways. Client tunnel termination and packet forwarding stay on the gateways themselves. Administration runs through the Controller, which coordinates cluster status, user and group provisioning, configuration distribution, node enrollment, software updates, audit logging, and state recovery.

## Purpose and constraints

The Controller is a single-instance modular monolith backed by PostgreSQL. Transport, privileged execution and certificate signing run in separate processes. Standalone and Integrated host layouts share these boundaries; deployment requirements and exclusions live in the [support scope](operations/production-deployment.md#support-scope).

Control and data planes stay separate at runtime. Client VPN sessions terminate on the ocserv nodes, and tunnel payloads never pass through the Controller, transportd, or the Relay. If the control plane goes offline, administrative writes, validation, and new command dispatch stop. Established client VPN tunnels stay up unless the local node crashes or an invalid ocserv reload disrupts the daemon. Production deployments require pre-provisioned cryptographic keys, working DNS and TLS, PostgreSQL 18, and the Signer service.

The Controller holds a PostgreSQL session advisory lock for scheduling. The schema owner applies Goose migrations; the runtime role only validates their history. Connection ownership binds commands to authenticated node sessions.

## High-level view

```mermaid
flowchart LR
    Operator["Operator browser"] -->|HTTPS| Gateway["Gateway: Web bundle and /api proxy"]
    Gateway --> Controller["Go Controller"]
    Controller --> Database[("PostgreSQL 18 and backups")]
    Controller -->|HTTPS| Signer["Signer"]
    Controller <-->|gRPC over UDS| Transportd["transportd"]
    Transportd <-->|"Iroh, direct or via the one Relay"| Agent["Agent"]
    Agent -->|UDS| Privd["privd"]
    Privd --> Ocserv["Local ocserv server"]
```

## Main pieces

| Process | Storage and secrets | Interfaces | If it stops |
| --- | --- | --- | --- |
| Gateway | Controller TLS key; no business state | TCP 443 to browsers; HTTP to the Controller | Web console and HTTP API become unreachable; Controller state and running nodes are unaffected. |
| Go Controller (single instance) | Owns trust, operations, outbox, and audit state in the database; holds the command-signing key, session and audit keys, database application credential, and Signer token | HTTP behind Gateway; client of the transportd socket; serves the trust socket; HTTPS to Signer | Request validation, durable writes, and command dispatch pause; queued operations remain in the outbox. |
| Database | Sole durable store for Controller state | Controller runtime, owner migration/retention, and backup clients with separate roles | Same impact as a Controller outage; restore using [database recovery](operations/incident-recovery.md#database-recovery). |
| transportd | Iroh endpoint key, Relay token, and Controller command verification key; no database credentials | gRPC `TransportService` on a Unix socket; calls the trust socket; Iroh to Agents | Command dispatch and result ingestion pause; in-flight outcomes may become `unknown` until reconciled. |
| Signer | Issuing intermediate key, HTTPS key, and durable certificate ledger | HTTPS `:9443`, on an internal network reachable by the Controller in Integrated mode | Certificate issuance, revocation, and secret sealing fail while unrelated workflows continue. |
| Relay | Relay TLS key and shared access token; no control-plane authority | HTTPS and UDP 7842 | Relay-routed control connections drop, though direct peer paths may stay up. Client VPN traffic is unaffected. |
| Agent | Local SQLite journal and Controller verification key | Outbound Iroh; Unix socket to privd | That node stops receiving commands and sending telemetry; its local journal persists across restarts. |
| privd | Root effect store, attestation key, Controller keyring, and the two sealing private keys | `/run/ocserv-platform/privd.sock`, no TCP listener | Privileged node operations fail or remain indeterminate. |
| upgrader | Root-owned operation intents, results and package spool | One-shot `ocservia-upgrader@<operation>.service`, started by privd or boot resume | The same durable operation resumes after failure or reboot; see [Agent lifecycle](operations/agent-lifecycle.md). |
| ocserv | VPN configuration, users and node TLS material | Client VPN tunnels; local occtl socket used by privd | VPN tunnels and packet forwarding stop on that host. |

At runtime, the Go Controller talks to `transportd` over a local Unix domain socket. `transportd` exchanges versioned Protocol Buffer messages with remote `Agent` processes over an Iroh overlay, either directly or through the dedicated Relay. On each managed host, the unprivileged `Agent` calls `privd` over a local Unix domain socket for root-level operations. Both the `transportd` control/trust sockets and the `privd` socket enforce peer UID and filesystem ownership checks. The Relay forwards encrypted packets without holding control-plane signing authority. Local development can use the [transport stub](#local-development) in place of the Iroh path. [Transport](#transport) and [Agent, privd and upgrader](#agent-privd-and-upgrader) cover process responsibilities, and [Stable contracts](reference/stable-contracts.md#commands-and-recovery) holds the wire and recovery rules.

## How a node change is applied

Controller database commits, network delivery and host effects do not share a distributed transaction. The following path stages intent atomically, executes on the node, then ingests durable evidence. State meanings and retry rules live in [Commands and recovery](reference/stable-contracts.md#commands-and-recovery).

### Code path of a controlled node operation

The table below traces `service:reload`. Other controlled operations share the operation outbox and Agent external-command pipeline. Each defines its own HTTP handlers, workspace authorization checks, and domain transactions at its entry point.

| Hop | Entry point | Owner and boundary |
| --- | --- | --- |
| Browser | [`NodeDetailView.vue`](../web/src/views/NodeDetailView.vue) → [`NodeActionDialog.vue`](../web/src/components/nodes/NodeActionDialog.vue) → [`api/operations.ts`](../web/src/api/operations.ts) `reloadService` → generated client → [`api/transport.ts`](../web/src/api/transport.ts) | The dialog submits and observes the command through `features/operations/node-operation.ts`; the adapter attaches `Idempotency-Key`, `If-Match`, and session credentials. UI visibility is not authorization. |
| HTTP | [`api/routes.go`](../control-plane/internal/api/routes.go) `POST /api/v1/nodes/{node_id}/service:reload` → [`requireOperationAuth`](../control-plane/internal/api/authorization.go) → [`createControlledCommand`](../control-plane/internal/api/operations.go) | Authenticates the caller, runs `validateBrowserMutation` (mutating requests must carry the trusted browser `Origin`), enforces workspace administrator authorization and payload validation, and returns HTTP `202` with the staged operation record. |
| Acceptance | [`operations.Service.Create`](../control-plane/internal/operations/service.go) | A single database transaction verifies the expected node revision, revalidates session and resource permissions, and writes the operation, outbox entry, and audit record. |
| Dispatch | [`operations.Worker.dispatch`](../control-plane/internal/operations/worker.go) → [`Service.Claim`](../control-plane/internal/operations/dispatch.go) → [`transportclient`](../control-plane/internal/transportclient/) | Claims up to 16 jobs (at most one per node) and dispatches concurrently across nodes (up to 8 goroutines, serial per node). Session ownership is enforced via Controller-signed `SessionGrantV1` monotonic `session_epoch` rather than per-command owner fences. `Service.MarkSent` records transmission only. |
| Transport | [`transportd`](../rust/crates/transportd/src/lib.rs) `send_command` | Unprivileged process that forwards the envelope over the authorized Iroh session. |
| Node | [`agent` `execute_external_command`](../rust/crates/agent/src/commands.rs) → [`CommandExecutor::prepare_external`](../rust/crates/agent/src/lib.rs) → [`command-journal`](../rust/crates/command-journal/src/lib.rs) `accept_command` → `PrivdClient` → [`privd`](../rust/crates/privd/src/lib.rs) `dispatch_attested` | The journal transitions through `Accepted` and `Running` before `privd` runs the compiled action and signs a receipt. A command reaches a terminal state only with a valid `privd` receipt; missing receipts, unclassified `privd` errors, transport drops, or replays of non-terminal entries settle as `Unknown` without re-executing. |
| Result | [`transportevents.Worker`](../control-plane/internal/transportevents/) → [`Service.Ingest`](../control-plane/internal/transportevents/ingress.go) | Verifies each incoming transport event and commits its result or telemetry in a single transaction. Upon owner reconnect, [`RecoverAmbiguousDispatched`](../control-plane/internal/operations/recovery.go) re-signs ambiguous commands as `RECONCILE_ONLY`; see [Controller delivery](reference/stable-contracts.md#controller-delivery). |

Privileged execution on a managed node is limited to compiled routines inside `privd`, which rejects arbitrary binaries, shell command strings, dynamic systemd unit names, and unconstrained filesystem paths.

Node enrollment uses a separate possession-proof handshake. Installation tokens
are short-lived and single-use, with retry restricted to the same endpoint and
recorded key binding. The root installer receives configuration over verified
HTTPS and gives the Agent only a one-way derived enrollment credential. It
registers the root-owned privd key, starts services and checks Controller-observed
online state. Ordinary Agent credentials cannot register a replacement root
key. See [enrollment](operations/agent-lifecycle.md#enroll-the-node).

## State and recovery boundaries

| State | Authority and persistence | Recovery consequence |
| --- | --- | --- |
| Node trust, desired state, operations and audit history | Controller database, accessed through domain Store contracts | When a commit outcome is uncertain, preserve the original operation ID and payload; client timeouts must not trigger uncoordinated duplicate submissions. |
| Command acceptance and results | Agent-owned SQLite journal | The local journal must persist across service restarts and package upgrades. Deleting it breaks replay detection and outcome reconciliation. |
| Privileged effects | Node-side effect records and signed privd receipts | Reconciliation requires cryptographic receipts bound to the specific command ID; observing the target configuration hash on disk does not prove a specific historical command succeeded. |
| Certificate issuance and revocation | Signer's durable ledger and issuing identity | Restoring the Controller database and Signer ledger must be coordinated before certificate operations resume. Recorded revocations do not terminate active VPN tunnels or publish external CRLs automatically. |
| Health and session observations | Agent reports ingested into Controller read models | Cached telemetry reflects the last ingested report and does not prove that the node or ocserv daemon is currently reachable. |

An outage of the Controller or its database halts request validation and durable writes. Queued operations stay in the outbox until they run after recovery or expire. If `Agent` or `privd` crashes during execution, the operation stays indeterminate even if network delivery succeeded. If the Relay becomes unreachable, control-plane sessions through that Relay drop until the Relay returns and the Controller reconciles pending node state.

Recovery procedures preserve command logs, local SQLite journals, endpoint identities, and monotonic sequence numbers. Restoring from a cold backup requires running the documented verification workflow. A restore provides no automatic failover and does not relax schema identity checks. See [incident recovery](operations/incident-recovery.md) and [Signer backup and restore](operations/incident-recovery.md#signer-backup-and-restore).

## Design tradeoffs and capacity

The Controller is a modular monolith in which domain services share relational database transactions. Keeping domain state changes, outbox staging, and audit records in one local transaction avoids two-phase commit or external message brokers while the deployment stays single-instance. [Controller assembly and roles](#controller-assembly-and-roles) describes how one process starts the HTTP server, worker, and scheduler together.

A database-backed transactional outbox means task leasing, historical audit queries, and live API writes share the same database connection pool and row locks. Polling loops backstop in-memory wakeups so queued commands drain after transient notification drops. Local `Agent` journals prevent duplicate side effects on redelivery, and ambiguous executions pause for explicit reconciliation.

Separating `transportd`, `Agent`, `privd`, and `upgrader` into distinct OS processes adds local IPC hops and systemd coordination, in exchange for keeping network-facing parsing and unprivileged state management separate from root execution and package lifecycle scripts.

End-to-end command throughput is bounded by database lock contention, outbox worker polling intervals, and serial execution of mutating commands on each node. The Controller [outbox worker](../control-plane/internal/operations/worker.go) dispatches across distinct nodes concurrently (up to 8 workers, at most one job per node per batch) while each node `Agent` runs mutating commands sequentially. The global [command limit](../control-plane/internal/operations/limit.go) enforces backpressure across nodes and workspaces.

Capacity diagnosis uses [queue metrics](reference/stable-contracts.md#controller-delivery), uncommitted task age, database lock waits and telemetry age.

## Component responsibilities

Exact rules and limits live in [Stable contracts](reference/stable-contracts.md).

### Controller assembly and roles

`cmd/ocserv-control` starts [`platform/app`](../control-plane/internal/platform/app/), which opens the database, runs the startup checks for the requested mode, and wires the domain services. Domain packages do not import assembly packages. Normal startup runs the HTTP server, worker, and scheduler in one Controller process in every environment; `--role` and split `api`, `worker`, and `scheduler` processes are unsupported, including in tests. One-shot migration, workspace provisioning, and administrator bootstrap commands exit before runtime services are constructed.

- The HTTP server serves the API and event streams.
- The worker runs the operation outbox worker, ingests transport events, runs trust convergence, and serves the trust socket that transportd calls.
- The scheduler runs one maintenance session at a time in the single active Controller, ticking every 30 seconds. Each fixed step runs under a bounded per-step timeout (`users`, `rollouts`, `telemetry`, `certificates`, `audit`, `retention`). Failures and timeouts in `rollouts`, `telemetry`, `certificates`, and `retention` typically stay local to the step. An audit integrity failure stops the Controller.
- On `SIGINT`/`SIGTERM` or the first runtime task error, the process stops HTTP admission and event streams, closes the trust socket, and waits up to `OCSERV_SHUTDOWN_TIMEOUT` for in-flight tasks.

The [scheduler](../control-plane/internal/platform/app/scheduler.go) continues with the remaining steps after a policy cleanup permission error, a database deadlock, or a serialization failure. Each failed step is logged with its name, duration, and last success time. Database loss or an uncertain commit ends the current pass and leaves HTTP running. The next tick starts a new pass through the domain services and their existing reconciliation rules. An unexpected user task failure or an audit integrity failure stops the scheduler and Controller. Cancelling the process context stops the maintenance loop.

Database ownership is split between two entry points. A separate one-shot `--migrate-only` run uses the owner connection to apply pending Goose migrations, check audit event authentication, and only then grant access to the unprivileged runtime role. The long-running process holds only runtime credentials. Normal startup validates the deployment and audit authenticity, and `/readyz` reads the core tables. Startup also checks the applied Goose version. The rules are in [Database](reference/stable-contracts.md#database).

### Local development

The loopback-only Compose stack uses the same local administrator, session
cookie and exact `Origin` checks as production. For a new development database:

```bash
# Keep the same key for this development database across restarts.
export OCSERV_SESSION_KEY="$(openssl rand -hex 32)"
compose=(docker compose -f deploy/compose/compose.yaml)
"${compose[@]}" up --build -d web
"${compose[@]}" run --rm --no-deps migrate --provision-management-workspace
```

Record the `workspace_id` from the provisioning log. Prepare an absolute path
`ADMIN_PASSWORD_FILE` with a development-only password, readable by container
UID 65534 and with mode `0400` or `0600`, as in [administrator bootstrap](operations/authentication.md#bootstrap-the-first-local-admin).
Then bootstrap the real administrator against that workspace:

```bash
"${compose[@]}" run --rm --no-deps \
  -e OCSERV_LOCAL_BOOTSTRAP_USERNAME=admin \
  -e OCSERV_LOCAL_BOOTSTRAP_WORKSPACE_ID='<workspace_id>' \
  -e OCSERV_LOCAL_BOOTSTRAP_PASSWORD_FILE=/run/secrets/local-bootstrap-password \
  -v "${ADMIN_PASSWORD_FILE}:/run/secrets/local-bootstrap-password:ro" \
  control-plane --bootstrap-local-admin
```

If upgrading a sandbox with a single `local-simulator` workspace, use its
existing ID for bootstrap instead of provisioning a second workspace. If the
database has conflicting workspaces or authority records, keep its backup and
reconcile it with the database owner; do not remove history to make login work.

Sign in at `http://localhost:4173`, the default `OCSERV_PUBLIC_ORIGIN`.
Use `localhost` so browsers permit the Secure session cookie on local HTTP.
If changing the browser-facing URL, set `OCSERV_PUBLIC_ORIGIN` to match it exactly.
These Compose settings and development secrets are not for production.

To exercise the regular Controller transport workers without Iroh, set a local
placeholder `OCSERV_CONTROLLER_ENDPOINT_ID` (64 lowercase hexadecimal digits,
not an identity for a managed Agent) and add `--profile transport-stub` to both
`up` and `down`. The stub authenticates the Controller's Unix socket peer by UID
and behaves as a transport with no connected Agents. It emits no events,
accepts no commands, and cannot substitute for managed transport or recovery.
Use real `transportd`, Agent and privd to verify node-side effects.

### Domain services and transactions

Names follow the responsibility being described: domain services own behavior; PostgreSQL stores expose transaction-bound persistence. Node IDs name managed nodes, while Endpoint IDs name transport identities. An Operation describes business intent; a Command is the signed execution request. A privd receipt proves an execution effect, while a Web workflow reference only locates server state.

Each domain service owns its business invariants and opens its own transaction. Consumers depend on narrow method sets defined where they are used. These interfaces mark Go package boundaries and are not runtime authorization boundaries.

| Consumer | Capability it consumes | Transaction owner |
| --- | --- | --- |
| `configplan.Service` | `operationCreator.Create` for Create and Apply | ConfigPlan owns its pre-read transactions. Operations commits command, Plan, outbox, and audit rows and revalidates mutation authority. |
| `useroperations.Service` | `userMutator.MutatePolicyEnforcement` for monthly reset and enforcement | UserOperations owns policy, claim, and receipt state. UserState commits desired state, command, outbox, and audit rows and checks fencing. |
| `api.Server` config-plan handlers and parent authorization | `ConfigPlans` (`Create`, `Get`, `Apply`, `Resource`) | Resource authorization stays in the parent; ConfigPlan owns pre-read transactions and mutation authorization is rechecked inside the operation transaction. |

- `platform/app` passes the configured service instances together with the caller's original request or scheduler context. Read-only and validation paths can run without a writer. A nil writer never falls back to another path and never lets a write succeed.
- All stores that take part in one business operation come from the same `postgres.Tx`; callers select the concrete store directly. Business locks use PostgreSQL transaction advisory locks. A commit acknowledgement error leaves the outcome unknown, so callers do not replay writes blindly. Only database-only claim, completion, reaping, and lease work uses the retrying helper.
- Operations owns trusted upgrade target preparation and transaction-time admission. ConfigPlan owns plan validation and pre-reads; Operations commits the resulting command.

### HTTP layer

[`internal/api`](../control-plane/internal/api/) owns HTTP server assembly, middleware, request/response helpers, handlers, and resource authorization against narrow consumer interfaces. Internal file and package layout under `internal/api` is not a public contract and may be refactored freely while preserving the HTTP wire and authorization boundaries.

- Assembly: `api.NewServer` builds the server from validated inputs. `newHTTPServer` in `platform/app` configures the shared domain services and passes all capabilities and final HTTP settings to `NewServer` in one call. A concrete typed nil is treated as a disabled capability, never replaced by a fallback service.
- Middleware order is fixed: `otelhttp -> requestContext -> limitBody -> timeout -> trackRequests -> routePaths -> ServeMux -> route wrapper -> handler`. Event streams bypass the request timeout and stay tracked for shutdown.
- Routing: method metadata comes from the ordinary `HandleFunc` registrations, and a conflicting or unsupported pattern panics at startup. [`routes_baseline_test.go`](../control-plane/internal/api/routes_baseline_test.go) verifies live route conformance, allowed methods, and authentication fail-closed behavior directly against [`openapi/openapi.yaml`](../openapi/openapi.yaml).

Authorization, event-stream ownership, shutdown, status codes, and error precedence are defined in [HTTP contracts](reference/stable-contracts.md#http-contracts).

### Web client

The Vue Web console lives in `web/src`. [`main.ts`](../web/src/main.ts) installs Pinia, routing and i18n. [`shared/routes.ts`](../web/src/shared/routes.ts) owns routes; [`App.vue`](../web/src/App.vue) coordinates session initialization, readiness refresh and post-login navigation.

In development, `npm run dev` proxies `/api` to `VITE_API_TARGET`. In production, Gateway serves the static bundle with `Cache-Control: no-cache` on HTML, and its [Caddyfile](../deploy/production/Caddyfile) proxies `/api/*`. The supported browser floor (Chrome 111, Safari 16.4, Firefox 128, and matching Chromium browsers) is the `build.target` in `vite.config.ts`.

API ownership:

- Handwritten `web/src/api` modules wrap `openapi-fetch` and generated OpenAPI types without owning UI state. The session's management workspace and mutation recovery follow [Web sessions and workspaces](reference/stable-contracts.md#web-sessions-and-workspaces).
- Domain API modules translate endpoint parameters and responses. Components import the owning module directly.
- Page read channels use [`read-request.ts`](../web/src/shared/read-request.ts) for independent cancellation and stale-read fencing. [`cursor-pages.ts`](../web/src/shared/cursor-pages.ts) owns cursor navigation and append mechanics; filters remain with the page. [`foreground-refresh.ts`](../web/src/shared/foreground-refresh.ts) merges invalidations and schedules REST refreshes without overlap.
- [`platform-events.ts`](../web/src/shared/platform-events.ts) owns the authenticated shell's single platform SSE connection and resume cursor. Each page selects events relevant to its own REST snapshot. Mutation tracking is independent of both the stream and the view lifecycle.
- [`eslint.config.ts`](../web/eslint.config.ts) enforces static import boundaries. API modules and the configuration and certificate feature composables cannot import views, the router, or the platform SSE store, and API modules cannot import feature composables.

[`node-list.ts`](../web/src/features/nodes/node-list.ts) owns list URL state;
[`node-detail.ts`](../web/src/features/nodes/node-detail.ts) owns node reads.
Configuration and certificate feature composables own forms and workflow
recovery. `features/node-workflow.ts` owns context fences, pending-mutation
tickets and in-memory grants; [`node-operation.ts`](../web/src/features/operations/node-operation.ts)
tracks operations independently of the page lifecycle. Observable recovery
rules live in [Web sessions and workspaces](reference/stable-contracts.md#web-sessions-and-workspaces).

### Users, groups and policy

Users and groups belong to one node. The Controller owns desired state; Agent snapshots supply observed state.

- `userstate` commits desired state, the node command, the outbox row, and the audit event in one transaction. `useroperations` owns policy, usage, and enforcement claims, and submits changes through `userstate`.
- Privd owns password and group effects and their authenticated desired-effect store. Only privd holds the purpose-separated private sealing keys.
- The Agent journals applied revisions and reports them with public state fingerprints in telemetry.
- Telemetry ingestion converts per-session byte counters into durable monthly and lifetime usage. The scheduler enforces quota and expiry by enqueuing typed `user_disable` operations, and re-enables users through deterministic enable operations at the start of a UTC month. Uncertain outcomes follow normal unknown reconciliation.

Request rules, limits, quota and expiry formats, and authorization checks are in [Users, groups and policy](reference/stable-contracts.md#users-groups-and-policy).

### Telemetry and fleet views

The unprivileged Agent sends a bounded, read-only telemetry batch to the Controller on a dedicated unidirectional Iroh stream. The transportd daemon forwards the events, and `transportevents.Service.Ingest` validates and stores them.

- The Controller classifies an ingestion failure before it moves the durable event cursor. A transient database error leaves the cursor where it was and retries with backoff. A permanently invalid payload is rolled back, recorded as bounded quarantine metadata without the raw payload, and the cursor advances in the same transaction, so one node cannot stall ingestion for the fleet.
- PostgreSQL stores raw samples in monthly partitions, and the scheduler computes rollups and applies retention.
- The HTTP API computes freshness (`fresh`, `stale`, `never`) at read time, and scheduler maintenance persists the offline transition separately. Session, username, and client IP detail belongs to the node session read model and is never a metric label.
- The Web console reads fleet state from `GET /api/v1/nodes`, node detail, and the node `sessions` and `telemetry` resources. The event stream only signals that a refetch is due.

Limits, windows, and retention periods are in [Telemetry](reference/stable-contracts.md#telemetry).

On each VPN node, ocserv connection and disconnection hooks and an optional Linux conntrack collector write metadata to a private SQLite queue. The collector associates the original connection tuple with the active VPN lease when the flow opens. This preserves the session identity if ocserv later reassigns the address. Only the optional collector service has the additional `CAP_NET_ADMIN` capability. The Agent batches queued events on its authenticated Iroh connection. The Controller commits them to PostgreSQL before acknowledging them. Web queries use the workspace-scoped audit API. [VPN audit history](reference/stable-contracts.md#vpn-audit-history)

### Transport

`ocservia-transportd` runs one Iroh endpoint that serves only the enrollment and Agent ALPNs. It exposes a versioned gRPC service to the Go Controller on a Unix socket, so Go packages never import Iroh types. It holds no database client or credentials.

- Both the administrative socket and the trust socket check the exact peer UID and filesystem identity on both sides of the connection. Shared group membership gives traversal only and never replaces UID authentication.
- The Controller supplies authoritative endpoint trust and signs session grants. Transportd verifies grants with pinned public keys and cannot mint them.
- Enrollment first verifies possession without writing, then atomically consumes the token and creates the node in the Controller transaction.
- Command writes and result ingestion are asynchronous paths. The worker classifies definite pre-send rejection separately from ambiguous stream outcomes.

Wire rules are in [Enrollment and transport](reference/stable-contracts.md#enrollment-and-transport) and [Commands and recovery](reference/stable-contracts.md#commands-and-recovery).

### Agent, privd and upgrader

The unprivileged `ocservia-agent` owns network connectivity and the local SQLite journal. The root daemon `ocservia-privd` performs privileged work, has no TCP listener, and serves only `/run/ocserv-platform/privd.sock`. It answers a fixed set of read-only queries without a signed command, and every mutation needs the original Controller-signed command.

- Privd authenticates the peer UID and independently verifies the signed payload using its own Controller keyring and node ID. It derives fixed adapter arguments and returns structured results. Ingress reads have a `5s` timeout separate from execution slots; `CompleteConfigApply` has a `75s` lifetime budget.
- The privd daemon keeps a root-only effect store under `/var/lib/ocservia-privd`. Its identity is authenticated, so a missing or mismatched database or HMAC key fails closed. The store and its key are backed up and restored together.
- Privd signs terminal results; the Agent journals result and proof atomically. Transportd forwards them, and the Controller verifies the registered node key. [Privd receipt v1](reference/stable-contracts.md#privd-receipt-v1) defines settlement and reconciliation.
- The privd daemon serializes `ocpasswd` and configuration publication through one adapter lock, so external tools must not modify the managed `ocpasswd` file while privd runs. Upstream dashboard code is not copied; its provenance is recorded in [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
- The upgrader runs as the one-shot `ocservia-upgrader@<operation>.service` that privd starts, so package changes run outside the Agent loop. For `agent.upgrade`, the first receipt records only that the upgrade was scheduled, and the final outcome is read later as an attested upgrade result. Across upgrades and rollbacks, the Agent, privd, and upgrader packages, the Controller trust state, the endpoint identity, the journals, and the effect store and keys stay a matched set. Procedures are in [Agent lifecycle](operations/agent-lifecycle.md).

### Certificates, secrets and Signer

Managed nodes generate certificate private keys locally and never send them to the Controller. The Controller stores no CA key and no node private key.

- The Controller owns administrator authorization, CSR and privd receipt verification, and certificate lifecycle state.
- The Signer is a separate Go module (`signer/`) and HTTPS service. It owns the online issuing intermediate key, HTTPS key, and bbolt ledger; the offline root CA stays with the operator. It neither issues the Controller's HTTPS certificate nor signs Controller commands.
- Nodes own certificate and purpose-specific sealing private keys. Public-key import is an operator procedure, and the browser seals user passwords before sending them to the Controller.

Issuance, revocation, P12 grants, sealing, idempotency, and ledger contracts live in [Certificates and Signer](reference/stable-contracts.md#certificates-and-signer). Operators follow [trusted public-key transfer](operations/production-deployment.md#trusted-public-key-transfer) and coordinated [Signer backup and restore](operations/incident-recovery.md#signer-backup-and-restore).

### Integrated deployment

Integrated mode runs the Controller stack, one Relay, and the Signer on a single host with one public IP and either two distinct DNS names or one shared DNS name. Edge, Gateway, the Controller, transportd, Relay, and Signer stay separate processes. Standalone is the default topology, and the lifecycle tools never convert between modes automatically.

```text
Distinct DNS names:
public TCP443 -> Edge:8443 (SNI only, PROXY output)
  Controller name -> Gateway:8443 (PROXY then TLS) -> control-plane:8080
  Relay name      -> Edge loopback:9443 (strip PROXY) -> Relay:8443 (TLS)
public UDP7842 -----------------------------------> Relay:7842

Shared DNS name (OCSERV_PUBLIC_HOST == OCSERV_RELAY_PUBLIC_HOST):
public TCP443 -> Edge:8443 (SNI only, PROXY output)
  Shared name     -> Gateway:8443 (PROXY then TLS)
                       /api/*, /healthz, /readyz -> control-plane:8080
                       /relay, /ping, /generate_204 -> Relay:8080 (internal)
                       /* -> static Web console
public UDP7842 -----------------------------------> Relay:7842 (TLS for QAD)

unknown/missing SNI or plaintext -> closed connection
```

- Only Edge publishes TCP 443 and only Relay publishes UDP 7842. Edge routes on the plaintext ClientHello SNI without TLS keys, a Docker socket, or privileges, and it fails closed on missing or unknown SNI and on non-TLS traffic.
- Gateway terminates Controller TLS and checks the Host or authority header before any API, Relay, or static handler. Edge attaches PROXY metadata for Gateway only, Gateway overwrites `X-Ocservia-Client-IP`, and the Controller trusts that header only from Gateway's application address. With distinct names, Edge strips the PROXY header toward Relay; with a shared name, Gateway proxies `/relay`, `/ping`, and `/generate_204` to Relay over the internal `gateway-relay` network. In both layouts Relay sees an internal container IP and cannot support original-IP abuse controls; Relay admission uses exact SNI (and Host in shared-domain mode) plus token authentication.
- Dedicated internal networks separate Edge and Gateway, Gateway and Relay (shared-domain mode), and Controller and Signer. Same-host transport still connects through the Relay's HTTPS hostname with full certificate verification, never a raw IP or disabled verification.
- Key material stays partitioned where domains are distinct: Gateway holds the Controller TLS keys, Relay holds the Relay TLS keys and shares the Relay token with transportd and nodes, and Signer owns its issuing key, HTTPS key, and ledger. When Controller and Relay share a single domain, Gateway and Relay share the single TLS certificate for that hostname (via the manual TLS secrets or read-only access to `gateway-acme` for UDP 7842 QUIC Address Discovery). Controller and Signer share only the API token. No token or TLS key is mounted into Edge.
- Certificates come from files (`OCSERV_TLS_MODE=manual`, the default) or from TLS-ALPN-01 through Edge's SNI routing (`OCSERV_TLS_MODE=acme`, Integrated only). With a shared domain under ACME, Gateway obtains and renews the certificate via TLS-ALPN-01. The pinned Relay reloads it for UDP 7842 on its 24-hour polling interval or at startup. The mode cannot change after installation.
- The mode, backend, topology, and ACME setting are bound in `deployment-profile.json`, and a conflicting change aborts preflight before services stop. Lifecycle scripts never reverse schema or state after a partial activation, reset node or Signer identity, or lower a recorded checkpoint.

Configuration and procedures are in [Integrated configuration](operations/production-deployment.md#integrated-configuration), and recovery is in [incident recovery](operations/incident-recovery.md) and [validation and release](development/release-checks.md).

### Relay build

The production Relay is the unmodified crates.io `iroh-relay` CLI under `MIT OR Apache-2.0`, with no source fork or authentication bypass. The word "Standalone" in the build name refers to the stand-alone binary. The Standalone deployment mode is unrelated.

- Entry point: `bash scripts/build-relay.sh <install-root> [release|debug]`. The production image build ([`relay.Dockerfile`](../deploy/production/relay.Dockerfile)), which the Integrated Relay service also uses, calls it.
- [`toolchains.lock`](../toolchains.lock) selects the Relay version, and [`scripts/checksums.txt`](../scripts/checksums.txt) pins the archive checksum before extraction.
- The build compiles with `--locked` against the reviewed [`relay.Cargo.lock`](../deploy/production/relay.Cargo.lock), which starts from the upstream archive lock plus security dependency updates. The endpoint workspace lock cannot constrain this build, and an unpinned `cargo install --version` build is not allowed.
- [Release Dependency Audit](../.github/workflows/security.yml) audits this lock separately during `Release Check`, and [`rust/deny.toml`](../rust/deny.toml) configures workspace advisory checks. The endpoint workspace uses crates.io `iroh` directly via [`rust/Cargo.toml`](../rust/Cargo.toml) and [`rust/Cargo.lock`](../rust/Cargo.lock).
- On a version change, verify the new archive checksum, extract it into a private directory, update only the required security dependencies, and keep the resulting lock. Do not replace it with the upstream lock without reviewing its security baseline.
- Production supports exactly one Relay ([Dedicated Relay](operations/production-deployment.md#dedicated-relay)).

## Development architecture

ocservia lives in a single repository organized around explicit module and process boundaries: the Go Controller is a domain-packaged modular monolith, the Rust crates isolate overlay transport (`transportd`), node state (`agent`), privileged execution (`privd`), and package lifecycle (`upgrader`), and the Vue frontend separates route views, workflow stores, handwritten API adapters, and generated schema bindings. New features should fit into the owning package or crate without introducing extra wrapper layers.

### Ownership and task navigation

Each linked document holds the detailed behavioral and compatibility rules for its boundary.

| Boundary / task | Responsibility and dependency direction | Read next |
| --- | --- | --- |
| Startup and assembly | `cmd` and `platform/app` wire dependencies, start the Controller runtime, and coordinate graceful shutdown. Domain packages must not import assembly packages. | [Controller assembly and roles](#controller-assembly-and-roles), [`platform/app`](../control-plane/internal/platform/app/) |
| HTTP compatibility | HTTP handlers decode requests, bind caller authentication and authorization context, and encode responses. Business invariants and transactions stay in domain services. | [HTTP layer](#http-layer), [HTTP contracts](reference/stable-contracts.md#http-contracts) |
| Controller services | Packages depend on narrow consumer interfaces defined where they are used, without speculative abstraction layers. | [Domain services and transactions](#domain-services-and-transactions) |
| Data and transactions | The initiating domain service owns `postgres.Tx` and uses its concrete stores to share one atomic transaction. SQL and driver-specific error handling stay in PostgreSQL persistence. | [PostgreSQL persistence](../control-plane/internal/database/postgres/), [Database](reference/stable-contracts.md#database), [Controller delivery](reference/stable-contracts.md#controller-delivery) |
| Runtime and privileges | `transportd` runs unprivileged on the Controller side for Iroh networking; `Agent`, `privd`, and `upgrader` run under separate OS accounts and systemd units on managed nodes. | [Transport](#transport), [Agent, privd and upgrader](#agent-privd-and-upgrader), [Agent lifecycle](operations/agent-lifecycle.md) |
| Web API and workspace | Views compose feature workflows and shared stores, which call handwritten `api/*.ts` adapters over the generated client. Session and workspace state stay in their canonical stores. | [Web client](#web-client), [Web sessions and workspaces](reference/stable-contracts.md#web-sessions-and-workspaces), [Production authentication](operations/authentication.md) |
| Users and telemetry | `userstate` and `useroperations` own desired state and policy. Telemetry ingestion and read models stay in the telemetry packages. | [Users, groups and policy](#users-groups-and-policy), [Telemetry and fleet views](#telemetry-and-fleet-views) |
| Certificates and Signer | The Controller verifies administrator authority and receipts, and the Signer owns issuing keys and the ledger. | [Certificates, secrets and Signer](#certificates-secrets-and-signer), [Certificates and Signer](reference/stable-contracts.md#certificates-and-signer) |
| Protocols and generated code | Protobuf (`proto/`) and OpenAPI (`openapi/openapi.yaml`) own wire schemas. Signatures and semantic hashes use versioned canonical transcripts; raw Protobuf wire bytes are never signed directly, and generated code stays isolated from handwritten domain logic. | [Schema sources and generation](reference/stable-contracts.md#schema-sources-and-generation), [Privd receipt v1](reference/stable-contracts.md#privd-receipt-v1), [command authorization](development/command-authorization-v1.md), [semantic hash v2](development/command-semantic-hash-v2.md) |
| Deployment | Production installs use pinned release artifacts, out-of-band secrets, and the repository's lifecycle scripts. | [Production deployment](operations/production-deployment.md), [Upgrade, rollback and uninstall](operations/production-deployment.md#upgrade-rollback-and-uninstall), [Agent lifecycle](operations/agent-lifecycle.md), [Integrated deployment](#integrated-deployment) |
| Validation | Changes are verified with the smallest test, lint, or integration suite that covers the affected contract. | [Validation and release](development/release-checks.md#choose-the-validation-scope) |

### Source dependency view

Arrows point from the importing package to the imported package. This graph shows the primary compile-time dependency direction (some views also import API adapters directly). It is distinct from the runtime process topology in [High-level view](#high-level-view), and compile-time package boundaries do not replace runtime privilege checks.

```mermaid
flowchart LR
    subgraph Web["web/src"]
        Views["views"] --> Features["features, shared stores"]
        Features --> Adapters["api/*.ts adapters"]
        Adapters --> Generated["api/generated client"]
    end
    subgraph Go["control-plane"]
        Cmd["cmd/ocserv-control"] --> App["internal/platform/app"]
        App --> HTTP["internal/api"]
        App --> Domain["domain packages"]
        HTTP --> Domain
        Domain --> DB["database/postgres"]
        App --> DB
        App --> Connection["database/connection"]
    end
    subgraph Rust["rust/crates"]
        Agent["agent"] --> Journal["command-journal"]
        Agent --> RustContracts["contracts, command-authorization"]
        Transportd["transportd"] --> RustContracts
        Privd["privd"] --> Adapter["ocserv-adapter"]
        Privd --> Upgrader["upgrader library"]
        Privd --> RustContracts
    end
```

The Signer service lives in its own Go module (`signer/`, wired via `go.work`) and communicates with the Controller only over HTTPS. On the Rust side, `privd` links the `upgrader` library to trigger the `ocservia-upgrader@` systemd unit, and `agent` pulls in `transportd` only as a `[dev-dependencies]` crate for tests. Exact crate dependencies are defined in `rust/Cargo.toml` and each crate's manifest.

## Where to read more

- [Repository README](../README.md)
- [Stable contracts](reference/stable-contracts.md)
- [Production deployment](operations/production-deployment.md)
- [Agent lifecycle](operations/agent-lifecycle.md)
- [Production authentication](operations/authentication.md)
- [Incident recovery](operations/incident-recovery.md)
- [Validation and release](development/release-checks.md)
- [Command authorization v1](development/command-authorization-v1.md)
- [Command semantic hash v2](development/command-semantic-hash-v2.md)
