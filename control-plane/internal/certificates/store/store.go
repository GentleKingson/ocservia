// Package store defines certificate persistence operations on a common transaction.
package store

import (
	"time"

	"github.com/google/uuid"
)

type Certificate struct {
	ID, WorkspaceID, NodeID, OperationID uuid.UUID
	CommonName, State, SerialNumber      string
	DNSNames                             []byte
	KeyBits                              uint32
	Version                              int64
	PublicKeySHA256                      []byte
	NotBefore, NotAfter, RevokedAt       *time.Time
	CreatedAt, UpdatedAt                 time.Time
}

type IssueState struct {
	WorkspaceID, NodeID           uuid.UUID
	CSR, ReceiptDigest, CSRDigest []byte
	State, ReceiptKey, CommonName string
	ActorID                       *uuid.UUID
	Version                       int64
	IssueVersion                  *int64
	ReceiptCurrent                bool
	DNSNames                      []byte
	KeyBits                       uint32
}

type IssueReceipt struct {
	NodeID                        uuid.UUID
	CSR, ReceiptDigest, CSRDigest []byte
	ReceiptKey                    string
	Current, KeyActive            bool
	IssueVersion                  int64
}

type Signing struct {
	ID, ActorID uuid.UUID
	Version     int64
	At          time.Time
}

type Issued struct {
	ID                      uuid.UUID
	Chain                   []byte
	IssueVersion            int64
	Serial                  string
	NotBefore, NotAfter, At time.Time
}

type PendingRevocation struct {
	OperationID, CommandID, WorkspaceID, NodeID uuid.UUID
	Envelope                                    []byte
}

type ActionBinding struct {
	WorkspaceID, NodeID uuid.UUID
	Version             int64
	Serial              string
	Chain               []byte
}

type Artifact struct {
	ID, OperationID uuid.UUID
	ExpiresAt       time.Time
	RequestHash     []byte
}

type PendingCSR struct {
	ID, WorkspaceID, NodeID, OperationID uuid.UUID
	CommonName                           string
	DNSNames                             []byte
	KeyBits                              uint32
	CreatedAt                            time.Time
}

type PendingArtifact struct {
	ID, WorkspaceID, NodeID, CertificateID, OperationID, RequesterID uuid.UUID
	CertificateVersion                                               uint64
	TokenSHA256                                                      []byte
	ExpiresAt, CreatedAt                                             time.Time
}

type SecretReference struct {
	ID, WorkspaceID                   uuid.UUID
	Provider, KeyPath, Version, State string
	RotatedAt                         *time.Time
	CreatedAt, UpdatedAt              time.Time
}
