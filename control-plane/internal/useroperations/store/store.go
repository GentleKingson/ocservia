// Package store defines the policy and batch persistence boundary.
package store

import (
	"time"

	"github.com/google/uuid"
)

type Policy struct {
	NodeID                                uuid.UUID
	Username, QuotaPeriod, QuotaDirection string
	QuotaBytes, Version                   int64
	ExpiresAt                             *time.Time
	CreatedAt, UpdatedAt                  time.Time
}

type PolicyState struct {
	Policy
	PeriodStart                      time.Time
	ObservedAt                       *time.Time
	ObservedRXBytes, ObservedTXBytes int64
	NodeStatus                       string
	DesiredEnabled                   bool
	DesiredRevision                  int64
	ObservedEnabled                  *bool
	ObservedRevision                 *int64
	OperationState                   *string
}

type Mutation struct {
	ID, WorkspaceID, NodeID  uuid.UUID
	Username, IdempotencyKey string
	Hash                     []byte
	Version                  int64
	At                       time.Time
}

type Candidate struct {
	NodeID                                      uuid.UUID
	Username, Cause                             string
	PolicyVersion, UserVersion, EnforcedVersion int64
	PeriodStart                                 time.Time
	Enabled                                     bool
}

type UsageCursor struct {
	Generation, VPNIP, BootID string
	Instance                  uuid.UUID
	Estimated                 bool
	SessionID, Username       string
	Connected, ObservedAt     time.Time
	RXBytes, TXBytes          int64
}

type UsageKey struct {
	SessionID string
	Connected time.Time
}

type UsageDelta struct {
	RXObservedAt, TXObservedAt *time.Time
	Username                   string
	Period                     string
	PeriodStart                time.Time
	RXBytes                    int64
	TXBytes                    int64
}
