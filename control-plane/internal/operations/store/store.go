package store

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

const ReconciliationAttemptLimit = 64

var ErrIdempotencyConflict = errors.New("idempotency key was reused with different input")

type Operation struct {
	Kind                   string     `json:"kind,omitempty"`
	ResourceKey            string     `json:"resource_key,omitempty"`
	NodeName               string     `json:"node_name,omitempty"`
	FailureCode            string     `json:"failure_code,omitempty"`
	FromVersion            string     `json:"from_version,omitempty"`
	ID                     string     `json:"id"`
	State                  string     `json:"state"`
	NodeID                 *string    `json:"node_id,omitempty"`
	CommandID              *string    `json:"command_id,omitempty"`
	ConfigApplyState       string     `json:"config_apply_state,omitempty"`
	ConfigApplyFailureCode string     `json:"config_apply_failure_code,omitempty"`
	AgentUpgradeState      string     `json:"agent_upgrade_state,omitempty"`
	AgentUpgradeTarget     string     `json:"agent_upgrade_target_version,omitempty"`
	Version                int64      `json:"version"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
	ExpiresAt              *time.Time `json:"expires_at,omitempty"`
}

type Summary struct {
	Active  int64 `json:"active"`
	Unknown int64 `json:"unknown"`
}

type QueuedIntent struct {
	ID, WorkspaceID, NodeID, CommandID uuid.UUID
	RequestID, TraceID, IdempotencyKey string
	RequestHash                        []byte
	ExpiresAt, CreatedAt               time.Time
}

type QueuedCommand struct {
	ID, OperationID, WorkspaceID, NodeID, OutboxID, EventID uuid.UUID
	PayloadType, IdempotencyKey, Traceparent                string
	ResourceType, ResourceKey                               *string
	Envelope                                                []byte
	ExpectedVersion                                         int64
	ExpiresAt, CreatedAt, AvailableAt                       time.Time
}

type Dispatch struct {
	AttemptID, CommandID, OperationID, OutboxID, NodeID, LeaseToken uuid.UUID
	Envelope                                                        []byte
	Traceparent                                                     string
}

type DispatchStatus struct {
	LeaseValid, AttemptValid, OwnsOutboxLock, ResultAfterAttempt bool
	CommandState                                                 string
	Envelope                                                     []byte
}

type QueueMetrics struct {
	Unpublished          int64   `json:"outbox_unpublished_total"`
	OldestAge            float64 `json:"outbox_oldest_age_seconds"`
	Queued               int64   `json:"command_queue_depth"`
	Unknown              int64   `json:"command_unknown_total"`
	ConfigRollbacks      int64   `json:"config_rollback_total"`
	ConfigFailedCritical int64   `json:"config_failed_critical_total"`
}

type RecoveryCommand struct {
	CommandID, OperationID, NodeID, OutboxID, AttemptID uuid.UUID
	Envelope                                            []byte
	CommandState, OperationState                        string
	Attempts, AttemptLimit                              int
	ExpiresAt                                           time.Time
}

type RecoveryUpdate struct {
	Command       RecoveryCommand
	Envelope      []byte
	ExpiresAt, At time.Time
	Schedule      bool
}

type AmbiguousDispatch struct {
	OperationID uuid.UUID
	Envelope    []byte
	ExpiresAt   time.Time
}

type RecoveryProjection struct {
	OperationID, CertificateID          uuid.UUID
	ConfigApply, Artifact, AgentUpgrade bool
	At                                  time.Time
}

type RolloutExclusion struct {
	NodeID string `json:"node_id"`
	Reason string `json:"reason"`
}

type HistoricalRolloutExclusion struct {
	Ordinal int    `json:"ordinal"`
	Raw     string `json:"raw"`
}

type Rollout struct {
	ID, WorkspaceID, CreatedBy, ActorSession uuid.UUID
	TargetVersion, State, Reason, PauseCode  string
	BatchSize, CurrentBatch                  int
	StopOnFailure                            bool
	RequestHash                              []byte
	Excluded                                 []RolloutExclusion
	HistoricalExclusions                     []HistoricalRolloutExclusion
	CreatedAt, UpdatedAt                     time.Time
}

type RolloutNode struct {
	NodeID          uuid.UUID
	Ordinal, Batch  int
	State           string
	OperationID     uuid.UUID
	FromVersion     string
	FailureCode     string
	DispatchVersion int64
	DispatchAttempt int
	DispatchLease   *time.Time
}

type PendingRollout struct {
	ID, WorkspaceID, CreatedBy, ActorSession uuid.UUID
	TargetVersion, Reason, IdempotencyKey    string
	BatchSize                                int
	RequestHash                              []byte
	Exclusions                               []RolloutExclusion
	CreatedAt                                time.Time
}

type RolloutTerminalNode struct {
	NodeID         uuid.UUID
	Ordinal, Batch int
	OperationID    uuid.UUID
	Outcome        string
}

type NodeState struct {
	WorkspaceID           uuid.UUID
	Version               int64
	AuthorizationRevision uint64
	Status                string
}

type RolloutClaim struct {
	State, NodeState string
	DispatchLease    *time.Time
}

type AgentObservation struct {
	Architecture, AgentVersion, OSRelease string
	LastHeartbeatAt                       *time.Time
}

type RolloutObservation struct {
	NodeID                                        uuid.UUID
	Status, Architecture, AgentVersion, OSRelease string
	LastHeartbeatAt                               *time.Time
	CapabilityOK, UpgradeActive                   bool
}

type PendingUpgrade struct {
	ID, WorkspaceID, NodeID                  uuid.UUID
	TargetVersion, Architecture, FromVersion string
	PackageSHA256                            []byte
	CreatedAt                                time.Time
}

type ScheduledUpgrade struct {
	OperationID, WorkspaceID, NodeID, CommandID                                                                 uuid.UUID
	TargetVersion, FromVersion, State, OperationState, NodeStatus, ObservedVersion, DurableState, DurableDetail string
	ScheduledAt, CreatedAt                                                                                      time.Time
	ObservedAt, LastHeartbeatAt                                                                                 *time.Time
}

type UpgradeTransition struct {
	OperationID, CommandID              uuid.UUID
	State, OperationState, CommandState string
	GenericTerminal                     bool
	At                                  time.Time
}
