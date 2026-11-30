package store

import (
	"time"

	"github.com/google/uuid"
)

type SimulationJob struct {
	OperationID, NodeID uuid.UUID
	Envelope            []byte
	Traceparent         string
}

type Simulation struct {
	WorkspaceID, NodeID, OperationID, CommandID uuid.UUID
	Endpoint                                    []byte
	Envelope                                    []byte
	RequestID, TraceID, Traceparent             string
	At, ExpiresAt                               time.Time
}

type GapNode struct {
	ID          uuid.UUID
	Traceparent string
}
