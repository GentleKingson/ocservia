package store

import (
	"time"

	"github.com/google/uuid"
)

type Node struct {
	WorkspaceID   uuid.UUID
	Version       int64
	OcservVersion string
}

type Plan struct {
	ID, WorkspaceID, NodeID, OperationID   uuid.UUID
	TemplateName, State, CandidateRedacted string
	ExpectedRevision                       int64
	CandidateHash, Result                  []byte
	Warnings                               []byte
	ExpiresAt, CreatedAt                   time.Time
}

type ApplyInput struct {
	NodeVersion, DesiredRevision int64
	Envelope                     []byte
}

type State struct {
	Revision, DesiredRevision int64
	Locked                    bool
	OcservVersion             string
}

type Proof struct {
	WorkspaceID, NodeID   uuid.UUID
	ExpectedRevision      int64
	CandidateHash, Result []byte
	ExpiresAt             time.Time
	State                 string
}

type PendingPlan struct {
	ID, WorkspaceID, NodeID         uuid.UUID
	CreatedBy                       *uuid.UUID
	TemplateName, CandidateRedacted string
	ExpectedRevision                uint64
	CandidateHash                   []byte
	Warnings                        []byte
	ExpiresAt, CreatedAt            time.Time
}

type PendingApply struct {
	ID, WorkspaceID, NodeID, PlanID   uuid.UUID
	ExpectedRevision, DesiredRevision uint64
	CandidateHash, PreviousHash       []byte
	CreatedAt                         time.Time
}
