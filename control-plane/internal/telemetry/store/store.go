// Package store defines persistence operations for telemetry ingestion, read models, observed state, and history.
package store

import (
	"encoding/json"
	"errors"
	"time"

	agentv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/agent/v1"
	"github.com/google/uuid"
)

var ErrInvalidJSON = errors.New("telemetry JSON is not PostgreSQL-compatible")

type Node struct {
	OwnerActive                                                              *bool
	ID                                                                       uuid.UUID
	Name, Status                                                             string
	Version                                                                  int64
	ConfigRevision                                                           int64
	ObservedAt, Heartbeat                                                    *time.Time
	BootID, InstanceID, AgentVersion, OcservVersion, OSRelease, Architecture string
	Ocserv, System, Path                                                     json.RawMessage
	Security, Health, Aggregate, Raw                                         uint64
	Sessions                                                                 int
	UpgradeEligible                                                          bool
}

type ReadSession struct {
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	ClientIP        string    `json:"client_ip"`
	VPNIP           *string   `json:"vpn_ip,omitempty"`
	ObservedAt      time.Time `json:"observed_at"`
	ConnectedAt     time.Time `json:"connected_at"`
	StartEstimated  *bool     `json:"start_estimated,omitempty"`
	BytesIn         int64     `json:"bytes_in"`
	BytesOut        int64     `json:"bytes_out"`
	BytesInMissing  bool      `json:"bytes_in_missing,omitempty"`
	BytesOutMissing bool      `json:"bytes_out_missing,omitempty"`
}

type IPBan struct {
	IP               string  `json:"ip"`
	SecondsRemaining *uint64 `json:"seconds_remaining,omitempty"`
}

type Snapshot struct {
	ObservedAt     time.Time       `json:"observed_at"`
	BootID         string          `json:"boot_id"`
	AgentInstance  uuid.UUID       `json:"agent_instance_id"`
	AgentVersion   string          `json:"agent_version"`
	OcservVersion  string          `json:"ocserv_version"`
	OSRelease      string          `json:"os_release"`
	Architecture   string          `json:"architecture,omitempty"`
	Ocserv         json.RawMessage `json:"ocserv"`
	System         json.RawMessage `json:"system"`
	Path           json.RawMessage `json:"path"`
	Dropped        DropCounters    `json:"dropped"`
	UpgradeResults []UpgradeResult `json:"upgrade_results,omitempty"`
}

// UpgradeResult is one bounded durable local upgrader outcome reported
// read-only by the Agent through its heartbeat.
type UpgradeResult struct {
	OperationID   uuid.UUID                        `json:"operation_id"`
	State         agentv1.AgentUpgradeOutcomeState `json:"state"`
	TargetVersion string                           `json:"target_version"`
	CompletedAt   time.Time                        `json:"completed_at"`
	Detail        string                           `json:"detail,omitempty"`
	Proof         *agentv1.AgentUpgradeResultProof `json:"privileged_result_proof,omitempty"`
}

type DropCounters struct {
	Security  uint64 `json:"security"`
	Health    uint64 `json:"health"`
	Aggregate uint64 `json:"aggregate"`
	Raw       uint64 `json:"raw"`
}

type Session struct {
	Generation      string    `json:"-"`
	BytesInMissing  bool      `json:"bytes_in_missing,omitempty"`
	BytesOutMissing bool      `json:"bytes_out_missing,omitempty"`
	StartEstimated  bool      `json:"start_estimated,omitempty"`
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	ClientIP        string    `json:"client_ip"`
	VPNIP           string    `json:"vpn_ip,omitempty"`
	ConnectedAt     time.Time `json:"connected_at"`
	BytesIn         int64     `json:"bytes_in"`
	BytesOut        int64     `json:"bytes_out"`
}

type User struct {
	Username string `json:"username"`
	Enabled  bool   `json:"enabled"`
	Revision uint64 `json:"revision"`
}

type Upgrade struct {
	OperationID                  uuid.UUID
	State, TargetVersion, Detail string
	CompletedAt                  time.Time
	Proof, PackageSHA256         []byte
}

type Sample struct {
	SampledAt time.Time `json:"sampled_at"`
	Metric    string    `json:"metric"`
	Value     float64   `json:"value"`
}

type Point struct {
	At      time.Time `json:"at"`
	Metric  string    `json:"metric"`
	Count   int64     `json:"count"`
	Minimum float64   `json:"minimum"`
	Maximum float64   `json:"maximum"`
	Average float64   `json:"average"`
}

type Group struct {
	Name     string   `json:"name"`
	Members  []string `json:"members"`
	Revision uint64   `json:"revision"`
}

type SecurityEvent struct {
	ID         uuid.UUID       `json:"id"`
	ObservedAt time.Time       `json:"observed_at"`
	Severity   string          `json:"severity"`
	Type       string          `json:"type"`
	Detail     json.RawMessage `json:"detail"`
}

type NodeQuery struct {
	After                                             uuid.UUID
	Name, Search, Sort                                string
	Heartbeat                                         *time.Time
	Trust, Connection, Freshness, Path, AgentVersions []string
	Limit                                             int
}

type SessionQuery struct {
	After, Search, Sort string
	ConnectedAt         time.Time
	Limit               int
}

type FleetSummary struct {
	Online       int    `json:"online"`
	Offline      int    `json:"offline"`
	SessionCount int64  `json:"session_count"`
	Observed     int    `json:"observed"`
	LastKnown    *int64 `json:"last_known,omitempty"`
}
