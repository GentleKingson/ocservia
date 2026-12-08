package postgres

import (
	"context"
	"time"

	transportstore "github.com/GentleKingson/ocservia/control-plane/internal/transportevents/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type TransportEventStore struct{ store }

func (t *Tx) TransportEventStore() TransportEventStore { return TransportEventStore{t.store} }

const platformEventRows = `SELECT e.event_id::text,e.node_id::text,e.event_type,e.traceparent,e.occurred_at,e.ingest_sequence
 FROM transport_events e JOIN nodes n ON n.id=e.node_id WHERE n.workspace_id=$1`

func scanPlatformEvent(r pgx.CollectableRow) (v transportstore.Event, err error) {
	err = r.Scan(&v.ID, &v.NodeID, &v.Type, &v.Traceparent, &v.OccurredAt, &v.Sequence)
	return
}

func (s TransportEventStore) Events(ctx context.Context, workspace, after uuid.UUID, limit int, descending bool) ([]transportstore.Event, error) {
	comparison, order := ">", "ASC"
	if descending {
		comparison, order = "<", "DESC"
	}
	query := platformEventRows
	args := []any{workspace, limit}
	if after != uuid.Nil {
		query += ` AND e.ingest_sequence ` + comparison + ` (SELECT c.ingest_sequence FROM transport_events c JOIN nodes cn ON cn.id=c.node_id WHERE c.event_id=$3 AND cn.workspace_id=$1)`
		args = append(args, after)
	}
	return collectRows(ctx, s.store, query+` ORDER BY e.ingest_sequence `+order+` LIMIT $2`, scanPlatformEvent, args...)
}

func (s TransportEventStore) StreamEvents(ctx context.Context, workspace uuid.UUID, after int64, limit int) ([]transportstore.Event, error) {
	return collectRows(ctx, s.store, platformEventRows+` AND e.ingest_sequence>$2 ORDER BY e.ingest_sequence LIMIT $3`, scanPlatformEvent, workspace, after, limit)
}

func (s TransportEventStore) EventSequence(ctx context.Context, workspace, event uuid.UUID) (v int64, err error) {
	if event == uuid.Nil {
		// This server-side position is never exposed as a cursor. A global
		// high-water avoids scanning other workspaces' history on latest.
		err = s.QueryRow(ctx, `SELECT COALESCE((SELECT ingest_sequence FROM transport_events ORDER BY ingest_sequence DESC LIMIT 1),0)`).Scan(&v)
		return
	}
	err = s.QueryRow(ctx, `SELECT e.ingest_sequence FROM transport_events e JOIN nodes n ON n.id=e.node_id WHERE e.event_id=$1 AND n.workspace_id=$2`, event, workspace).Scan(&v)
	return
}

func (s TransportEventStore) InvalidateCursor(ctx context.Context) error {
	if _, err := s.Exec(ctx, `UPDATE transport_events SET transport_cursor_valid=false WHERE transport_cursor_valid`); err != nil {
		return err
	}
	_, err := s.Exec(ctx, `UPDATE transport_event_cursor SET valid=false,updated_at=now() WHERE singleton`)
	return err
}

type TransportIngressStore struct{ store }

// LockTransportEventOrder must precede other locks in transactions that append
// transport events. A sequence allocated by an uncommitted writer must never
// become visible after a higher sequence has been returned to an SSE reader.
func (t *Tx) LockTransportEventOrder(ctx context.Context) error {
	_, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(734821034)`)
	return err
}

func (t *Tx) TransportIngressStore() TransportIngressStore {
	return TransportIngressStore{t.store}
}
func (s TransportIngressStore) SaveBusiness(ctx context.Context) error {
	_, err := s.Exec(ctx, `SAVEPOINT transport_event_business`)
	return err
}
func (s TransportIngressStore) RollbackBusiness(ctx context.Context) error {
	_, err := s.Exec(ctx, `ROLLBACK TO SAVEPOINT transport_event_business`)
	return err
}
func (s TransportIngressStore) ReleaseBusiness(ctx context.Context) error {
	_, err := s.Exec(ctx, `RELEASE SAVEPOINT transport_event_business`)
	return err
}
func (s TransportIngressStore) LockTrust(ctx context.Context, node uuid.UUID, endpoint []byte) (v transportstore.IngressTrust, err error) {
	err = s.QueryRow(ctx, `SELECT n.workspace_id,n.status,k.state FROM nodes n JOIN node_endpoint_keys k ON k.node_id=n.id WHERE n.id=$1 AND k.endpoint_id=$2 FOR NO KEY UPDATE OF n,k`, node, endpoint).Scan(&v.WorkspaceID, &v.NodeStatus, &v.EndpointState)
	return
}
func (s TransportIngressStore) LockTrustShared(ctx context.Context, node uuid.UUID, endpoint []byte) (v transportstore.IngressTrust, err error) {
	err = s.QueryRow(ctx, `SELECT n.workspace_id,n.status,k.state FROM nodes n JOIN node_endpoint_keys k ON k.node_id=n.id WHERE n.id=$1 AND k.endpoint_id=$2 FOR SHARE OF n,k`, node, endpoint).Scan(&v.WorkspaceID, &v.NodeStatus, &v.EndpointState)
	return
}
func (s TransportIngressStore) InsertEvent(ctx context.Context, v transportstore.TransportEvent) (bool, error) {
	n, err := s.Exec(ctx, `INSERT INTO transport_events(event_id,node_id,event_type,occurred_at,traceparent,payload)VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(event_id) DO NOTHING`, v.ID, v.NodeID, v.Type, v.At, v.Traceparent, v.Payload)
	return n != 0, err
}
func (s TransportIngressStore) NodeStatus(ctx context.Context, node uuid.UUID, state string, at time.Time) error {
	_, err := s.Exec(ctx, `UPDATE nodes SET status=$2,updated_at=$3,version=version+1 WHERE id=$1 AND status IN ('active','offline') AND status IS DISTINCT FROM $2`, node, state, at)
	return err
}
func (s TransportIngressStore) InsertQuarantine(ctx context.Context, v transportstore.Quarantine) (bool, error) {
	n, err := s.Exec(ctx, `INSERT INTO transport_event_quarantine(event_id,node_id,event_type,payload_sha256,reason_code,reason_detail,observed_at)VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(event_id) DO NOTHING`, v.EventID, v.NodeID, v.Type, v.PayloadHash, v.ReasonCode, v.ReasonDetail, v.At)
	return n != 0, err
}
func (s TransportIngressStore) Quarantine(ctx context.Context, id uuid.UUID) (v transportstore.Quarantine, err error) {
	err = s.QueryRow(ctx, `SELECT node_id,event_type,payload_sha256 FROM transport_event_quarantine WHERE event_id=$1`, id).Scan(&v.NodeID, &v.Type, &v.PayloadHash)
	return
}
func (s TransportIngressStore) QuarantineAlert(ctx context.Context, id, workspace uuid.UUID, v transportstore.Quarantine) error {
	_, err := s.Exec(ctx, `INSERT INTO security_alerts(id,workspace_id,severity,kind,node_id,resource_type,resource_id,created_at)VALUES($1,$2,'high','transport_event.permanent_invalid',$3,'transport_event',$4,$5)`, id, workspace, v.NodeID, v.EventID, v.At)
	return err
}
func (s TransportIngressStore) AdvanceCursor(ctx context.Context, event uuid.UUID, at time.Time) error {
	_, err := s.Exec(ctx, `INSERT INTO transport_event_cursor(singleton,event_id,valid,updated_at)VALUES(true,$1,true,$2) ON CONFLICT(singleton) DO UPDATE SET event_id=EXCLUDED.event_id,valid=true,updated_at=EXCLUDED.updated_at`, event, at)
	return err
}
func (s TransportIngressStore) LastEventID(ctx context.Context) (id uuid.UUID, err error) {
	err = s.QueryRow(ctx, `SELECT event_id FROM transport_event_cursor WHERE singleton AND valid`).Scan(&id)
	return
}
