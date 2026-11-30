package store

import (
	"time"

	"github.com/google/uuid"
)

type Eligible struct {
	NodeID, CertificateID, OperationID, RequesterID uuid.UUID
	CertificateVersion                              uint64
	Digest                                          []byte
	Size                                            int64
	ArtifactExpires, CertificateExpires             time.Time
}
type Consumption struct {
	ID, GrantID, ActorID, SessionID, NodeID, CertificateID, OperationID uuid.UUID
	CertificateVersion                                                  uint64
	Grant, Digest                                                       []byte
	Size                                                                int64
	RequestID                                                           string
}
type Finalized struct {
	WorkspaceID, NodeID, CertificateID, ActorID, SessionID uuid.UUID
	Digest                                                 []byte
	Size                                                   int64
	RequestID                                              string
}
type PendingConsumption struct {
	ID, GrantID, ActorID uuid.UUID
	Grant, Digest        []byte
	Size                 int64
	ExpiresAt            time.Time
}
