// Package store defines the desired-state transaction boundary.
package store

import (
	"time"

	"github.com/google/uuid"
)

type Desired struct {
	NodeID            uuid.UUID
	Kind, Name        string
	Version, Revision int64
	Members           []string
	At                time.Time
}

type Revision struct {
	State, Kind string
}

type Resource struct {
	Kind             string     `json:"kind"`
	Name             string     `json:"name"`
	DesiredEnabled   *bool      `json:"desired_enabled,omitempty"`
	ObservedEnabled  *bool      `json:"observed_enabled,omitempty"`
	DesiredMembers   []string   `json:"desired_members,omitempty"`
	ObservedMembers  []string   `json:"observed_members,omitempty"`
	DesiredVersion   *int64     `json:"desired_version,omitempty"`
	DesiredRevision  *int64     `json:"desired_revision,omitempty"`
	ObservedRevision *int64     `json:"observed_revision,omitempty"`
	OperationID      *uuid.UUID `json:"operation_id,omitempty"`
	OperationState   *string    `json:"operation_state,omitempty"`
	ObservedAt       *time.Time `json:"observed_at,omitempty"`
	// These fields drive convergence and recovery, but are not API fields.
	NodeStatus   string  `json:"-"`
	CommandState *string `json:"-"`
	PayloadType  *string `json:"-"`
}
