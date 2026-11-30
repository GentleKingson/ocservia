package store

import (
	"time"

	"github.com/google/uuid"
)

type Token struct {
	ID, WorkspaceID        uuid.UUID
	Hash                   []byte
	Environment, CreatedBy string
	ExpectedName           *string
	Endpoint               []byte
	ExpectedEndpoint       []byte
	ConsumedNode           *uuid.UUID
	ExpiresAt, CreatedAt   time.Time
	ConsumedAt             *time.Time
}

type Node struct {
	ID, WorkspaceID             uuid.UUID
	Name, Status, EndpointState string
	Endpoint                    []byte
	AuthorizationRevision       uint64
	Version                     int64
}

type SealingKey struct {
	Purpose, Version int32
	ID               string
	Digest           []byte
}

type Lock uint8

const (
	Unlocked Lock = iota
	ForUpdate
	ForShare
)
