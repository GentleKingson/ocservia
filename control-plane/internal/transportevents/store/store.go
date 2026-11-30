package store

import (
	"time"

	"github.com/google/uuid"
)

type Event struct {
	ID          string    `json:"id"`
	NodeID      string    `json:"node_id"`
	Type        string    `json:"type"`
	Traceparent string    `json:"traceparent"`
	OccurredAt  time.Time `json:"occurred_at"`
	Sequence    int64     `json:"-"`
}

type IngressTrust struct {
	WorkspaceID               uuid.UUID
	NodeStatus, EndpointState string
}

type TransportEvent struct {
	ID, NodeID        uuid.UUID
	Type, Traceparent string
	Payload           []byte
	At                time.Time
}

type Quarantine struct {
	EventID, NodeID          uuid.UUID
	Type                     int32
	PayloadHash              []byte
	ReasonCode, ReasonDetail string
	At                       time.Time
}

type ResultCommand struct {
	OperationID           uuid.UUID
	Compacted             bool
	Envelope              []byte
	State                 string
	CreatedAt, ExpiresAt  time.Time
	ReceiptRecovery       bool
	DispatchInFlight      bool
	AttemptID, LeaseToken uuid.UUID
}

type Result struct {
	EventID, CommandID, IdempotencyKey uuid.UUID
	PayloadHash, Bytes                 []byte
	HashVersion                        int16
	State                              string
	ErrorCode                          *string
	AcceptedAt                         *time.Time
	CompletedAt                        time.Time
	Replayed                           bool
	VerificationStatus                 string
	FailureReason, KeyID               *string
	ReceiptHash, Proof                 []byte
	EffectSequence                     *int64
}

type ResultOperation struct {
	ID, WorkspaceID    uuid.UUID
	RequestID, TraceID string
}

type ConfigOutcome struct {
	OperationID, NodeID, AlertID, WorkspaceID uuid.UUID
	State                                     string
	FailureCode                               *string
	Revision                                  uint64
	CandidateHash                             []byte
	At                                        time.Time
}

type CSROutcome struct {
	CertificateID, OperationID            uuid.UUID
	State                                 string
	DER, PublicHash, ReceiptHash, CSRHash []byte
	KeyID                                 *string
	At                                    time.Time
	VerifiedAt                            *time.Time
}

type RevokeOutcome struct {
	CertificateID, NodeID uuid.UUID
	State, Reason         string
	RevokedAt             *time.Time
	At                    time.Time
}

type ArtifactOutcome struct {
	ArtifactID, OperationID uuid.UUID
	State                   string
	Digest                  []byte
	Size                    *int64
	At                      time.Time
}
