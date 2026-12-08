package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	operationstore "github.com/GentleKingson/ocservia/control-plane/internal/operations/store"
	"github.com/google/uuid"
)

type OperationStore struct{ store }

func (t *Tx) OperationStore() OperationStore { return OperationStore{t.store} }

func (s OperationStore) LockNode(ctx context.Context, id uuid.UUID) (v operationstore.NodeState, err error) {
	err = s.QueryRow(ctx, `SELECT workspace_id,version,authorization_revision,status FROM nodes WHERE id=$1 FOR NO KEY UPDATE`, id).Scan(&v.WorkspaceID, &v.Version, &v.AuthorizationRevision, &v.Status)
	return
}

func (s OperationStore) HasCapability(ctx context.Context, node uuid.UUID, capability string) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM node_capabilities WHERE node_id=$1 AND capability=$2 AND approved=true)`, node, capability).Scan(&v)
	return
}

const attestationReadyForNode = `EXISTS(SELECT 1 FROM node_capabilities WHERE node_id=node.id AND capability='privd_result_attestation_v1' AND approved=true)
	AND EXISTS(SELECT 1 FROM node_privd_attestation_keys WHERE node_id=node.id AND state='active' AND (valid_until IS NULL OR valid_until>now()))`

func (s OperationStore) AttestationReady(ctx context.Context, node uuid.UUID) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT `+attestationReadyForNode+` FROM (VALUES ($1::uuid)) AS node(id)`, node).Scan(&v)
	return
}

func (s OperationStore) HasSession(ctx context.Context, node uuid.UUID, session, boot string) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM node_sessions s JOIN node_observed_snapshots o ON o.node_id=s.node_id WHERE s.node_id=$1 AND s.session_id=$2 AND o.boot_id=$3)`, node, session, boot).Scan(&v)
	return
}

func (s OperationStore) HasIPBan(ctx context.Context, node uuid.UUID, ip string) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM node_ip_bans WHERE node_id=$1 AND ip=$2::inet)`, node, ip).Scan(&v)
	return
}

func (s OperationStore) QueueMetrics(ctx context.Context, workspaceID uuid.UUID, all bool) (v operationstore.QueueMetrics, err error) {
	if all {
		err = s.QueryRow(ctx, `SELECT count(*),COALESCE(extract(epoch FROM now()-min(o.created_at)),0),
			(SELECT count(*) FROM commands WHERE state='queued'),
			(SELECT count(*) FROM commands WHERE state='unknown'),
			(SELECT count(*) FROM config_apply_operations WHERE state='rolled_back'),
			(SELECT count(*) FROM config_apply_operations WHERE state='failed_critical')
			FROM outbox_events o WHERE o.published_at IS NULL`).
			Scan(&v.Unpublished, &v.OldestAge, &v.Queued, &v.Unknown, &v.ConfigRollbacks, &v.ConfigFailedCritical)
		return
	}
	err = s.QueryRow(ctx, `SELECT count(*),COALESCE(extract(epoch FROM now()-min(o.created_at)),0),
		(SELECT count(*) FROM commands WHERE state='queued' AND workspace_id=$1),
		(SELECT count(*) FROM commands WHERE state='unknown' AND workspace_id=$1),
		(SELECT count(*) FROM config_apply_operations WHERE state='rolled_back' AND workspace_id=$1),
		(SELECT count(*) FROM config_apply_operations WHERE state='failed_critical' AND workspace_id=$1)
		FROM outbox_events o JOIN commands c ON c.id=o.command_id WHERE o.published_at IS NULL AND c.workspace_id=$1`, workspaceID).
		Scan(&v.Unpublished, &v.OldestAge, &v.Queued, &v.Unknown, &v.ConfigRollbacks, &v.ConfigFailedCritical)
	return
}

func (s OperationStore) ExpireQueued(ctx context.Context) error {
	// A leased command has an uncertain dispatch outcome. Only reconciliation
	// may resolve it, even when its execution deadline has already elapsed.
	commands, err := collectColumn[uuid.UUID](ctx, s.store, `SELECT c.id FROM commands c
		JOIN outbox_events o ON o.command_id=c.id
		WHERE c.state='queued' AND c.expires_at<=now()
		AND NOT EXISTS(SELECT 1 FROM node_command_leases lease WHERE lease.command_id=c.id)
		ORDER BY o.id FOR UPDATE OF o SKIP LOCKED`)
	if err != nil || len(commands) == 0 {
		return err
	}
	// Recheck under the outbox locks in a fresh READ COMMITTED snapshot.
	ids, err := collectColumn[uuid.UUID](ctx, s.store, `WITH expired AS (
		UPDATE commands SET state='expired',updated_at=now()
		WHERE id=ANY($1::uuid[]) AND state='queued' AND expires_at<=now()
		AND NOT EXISTS(SELECT 1 FROM node_command_leases lease WHERE lease.command_id=commands.id)
		RETURNING id,operation_id
	), stopped AS (
		UPDATE outbox_events SET published_at=now(),locked_by=NULL,locked_until=NULL,last_error='command expired before dispatch'
		FROM expired WHERE outbox_events.command_id=expired.id RETURNING expired.operation_id
	) UPDATE operations SET state='expired',version=version+1,updated_at=now(),completed_at=now()
	FROM stopped WHERE operations.id=stopped.operation_id AND operations.state='queued' RETURNING operations.id`, commands)
	if err != nil || len(ids) == 0 {
		return err
	}
	eventIDs := make([]uuid.UUID, len(ids))
	for i := range ids {
		eventIDs[i], err = uuid.NewV7()
		if err != nil {
			return err
		}
	}
	if _, err := s.Exec(ctx, `INSERT INTO operation_events(id,operation_id,state,occurred_at) SELECT u.id,u.operation_id,'expired',now() FROM unnest($1::uuid[],$2::uuid[]) AS u(id,operation_id)`, eventIDs, ids); err != nil {
		return err
	}
	_, err = s.Exec(ctx, `UPDATE config_apply_operations SET state='expired',updated_at=now() WHERE operation_id=ANY($1::uuid[]) AND state='queued'`, ids)
	return err
}

const operationColumns = `o.id::text,o.state,o.node_id::text,o.command_id::text,o.version,o.created_at,o.updated_at,o.expires_at,COALESCE(x.state,''),COALESCE(x.failure_code,''),COALESCE(u.state,''),COALESCE(u.target_version,''),COALESCE(c.payload_type,''),COALESCE(c.resource_key,''),COALESCE(n.name,''),COALESCE(u.from_version,''),COALESCE(CASE WHEN o.state IN ('failed','unknown','rolled_back') THEN (SELECT error_code FROM agent_command_results WHERE command_id=o.command_id ORDER BY created_at DESC,event_id DESC LIMIT 1) END,'')`
const operationJoins = ` FROM operations o LEFT JOIN config_apply_operations x ON x.operation_id=o.id LEFT JOIN agent_upgrade_operations u ON u.operation_id=o.id LEFT JOIN commands c ON c.id=o.command_id LEFT JOIN nodes n ON n.id=o.node_id`
const activeOperation = `state NOT IN ('succeeded','failed','expired','rolled_back','drifted','superseded','unknown')`

func scanOperation(row interface{ Scan(...any) error }, hash *[]byte) (v operationstore.Operation, err error) {
	args := []any{&v.ID, &v.State, &v.NodeID, &v.CommandID, &v.Version, &v.CreatedAt, &v.UpdatedAt, &v.ExpiresAt, &v.ConfigApplyState, &v.ConfigApplyFailureCode, &v.AgentUpgradeState, &v.AgentUpgradeTarget, &v.Kind, &v.ResourceKey, &v.NodeName, &v.FromVersion, &v.FailureCode}
	if hash != nil {
		args = append(args, hash)
	}
	if err = row.Scan(args...); err != nil {
		return operationstore.Operation{}, err
	}
	return
}

func (s OperationStore) Get(ctx context.Context, id uuid.UUID) (operationstore.Operation, error) {
	return scanOperation(s.QueryRow(ctx, `SELECT `+operationColumns+operationJoins+` WHERE o.id=$1`, id), nil)
}

func (s OperationStore) OperationState(ctx context.Context, id uuid.UUID) (state string, err error) {
	err = s.QueryRow(ctx, `SELECT state FROM operations WHERE id=$1`, id).Scan(&state)
	return
}

func (s OperationStore) ListInWorkspace(ctx context.Context, workspace, after uuid.UUID, limit int, active bool) ([]operationstore.Operation, error) {
	query := `SELECT ` + operationColumns + operationJoins + ` WHERE true`
	args := []any{limit}
	if workspace != uuid.Nil {
		args = append(args, workspace)
		query += ` AND o.workspace_id=$2`
	}
	if after != uuid.Nil {
		args = append(args, after)
		query += fmt.Sprintf(` AND o.id<$%d`, len(args))
	}
	if active {
		query += ` AND o.` + activeOperation
	}
	query += ` ORDER BY o.id DESC LIMIT $1`
	return collectRows(ctx, s.store, query, func(r Rows) (operationstore.Operation, error) {
		return scanOperation(r, nil)
	}, args...)
}

func (s OperationStore) SummaryInWorkspace(ctx context.Context, workspace uuid.UUID) (v operationstore.Summary, err error) {
	if workspace == uuid.Nil {
		err = s.QueryRow(ctx, `SELECT count(*) FILTER (WHERE `+activeOperation+`),count(*) FILTER (WHERE state='unknown') FROM operations`).Scan(&v.Active, &v.Unknown)
		return
	}
	err = s.QueryRow(ctx, `SELECT count(*) FILTER (WHERE `+activeOperation+`),count(*) FILTER (WHERE state='unknown') FROM operations WHERE workspace_id=$1`, workspace).Scan(&v.Active, &v.Unknown)
	return
}

func (s OperationStore) FindIdempotent(ctx context.Context, workspace uuid.UUID, key string) (v operationstore.Operation, hash []byte, err error) {
	v, err = scanOperation(s.QueryRow(ctx, `SELECT `+operationColumns+`,o.request_hash`+operationJoins+` WHERE o.workspace_id=$1 AND o.idempotency_key=$2`, workspace, key), &hash)
	if errors.Is(err, database.ErrNotFound) {
		return operationstore.Operation{}, nil, nil
	}
	return
}

func (s OperationStore) Events(ctx context.Context, id, after uuid.UUID, limit int) ([]operationstore.Event, error) {
	query := `SELECT id::text,operation_id::text,state,occurred_at,sequence FROM operation_events WHERE operation_id=$1 ORDER BY sequence LIMIT $2`
	args := []any{id, limit}
	if after != uuid.Nil {
		query = `SELECT id::text,operation_id::text,state,occurred_at,sequence FROM operation_events WHERE operation_id=$1 AND sequence>COALESCE((SELECT sequence FROM operation_events WHERE id=$2 AND operation_id=$1),0) ORDER BY sequence LIMIT $3`
		args = []any{id, after, limit}
	}
	return collectRows(ctx, s.store, query, func(r Rows) (v operationstore.Event, err error) {
		err = r.Scan(&v.ID, &v.OperationID, &v.State, &v.OccurredAt, &v.Sequence)
		return
	}, args...)
}

func (s OperationStore) EventSequence(ctx context.Context, operation, event uuid.UUID) (sequence int64, err error) {
	err = s.QueryRow(ctx, `SELECT sequence FROM operation_events WHERE id=$1 AND operation_id=$2`, event, operation).Scan(&sequence)
	return
}

// supersedeQueuedCommands transitions pre-locked outbox candidates to superseded
// after rechecking queued+unleased command eligibility in outbox->command lock order.
func supersedeQueuedCommands(ctx context.Context, s store, commands []uuid.UUID, at time.Time, reason string) (bool, error) {
	changed := false
	for _, command := range commands {
		var operation uuid.UUID
		err := s.QueryRow(ctx, `SELECT operation_id FROM commands WHERE id=$1 AND state='queued' AND NOT EXISTS(SELECT 1 FROM node_command_leases l WHERE l.command_id=commands.id) FOR UPDATE`, command).Scan(&operation)
		if errors.Is(err, database.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if _, err := s.Exec(ctx, `UPDATE commands SET state='superseded',updated_at=$2 WHERE id=$1`, command, at); err != nil {
			return false, err
		}
		if _, err := s.Exec(ctx, `UPDATE operations SET state='superseded',version=version+1,updated_at=$2,completed_at=$2 WHERE id=$1 AND state='queued'`, operation, at); err != nil {
			return false, err
		}
		if _, err := s.Exec(ctx, `UPDATE outbox_events SET published_at=$2,last_error=$3 WHERE command_id=$1`, command, at, reason); err != nil {
			return false, err
		}
		if err := (OperationStore{s}).appendEvent(ctx, operation, "superseded", at); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func (s OperationStore) SupersedePending(ctx context.Context, node uuid.UUID, payload string, at time.Time) error {
	// Dispatch and command result ingestion lock outbox_events before commands.
	// Lock outbox first and recheck eligibility after acquiring the lock so a
	// concurrent dispatch claim cannot deadlock or be superseded in flight.
	commands, err := collectColumn[uuid.UUID](ctx, s.store, `SELECT o.command_id FROM outbox_events o
		WHERE o.published_at IS NULL AND o.locked_by IS NULL
		AND EXISTS(SELECT 1 FROM commands c WHERE c.id=o.command_id AND c.node_id=$1 AND c.payload_type=$2 AND c.state='queued'
			AND NOT EXISTS(SELECT 1 FROM node_command_leases l WHERE l.command_id=c.id))
		ORDER BY o.id FOR UPDATE`, node, payload)
	if err != nil {
		return err
	}
	_, err = supersedeQueuedCommands(ctx, s.store, commands, at, "superseded by newer intent")
	return err
}

func (s OperationStore) InsertIntent(ctx context.Context, v operationstore.QueuedIntent) error {
	n, err := s.Exec(ctx, `INSERT INTO operations(id,workspace_id,node_id,command_id,state,version,request_id,trace_id,idempotency_key,request_hash,expires_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,'queued',1,$5,$6,$7,$8,$9,$10,$10)
		ON CONFLICT (workspace_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`, v.ID, v.WorkspaceID, v.NodeID, v.CommandID, v.RequestID, v.TraceID, v.IdempotencyKey, v.RequestHash, v.ExpiresAt, v.CreatedAt)
	if err == nil && n == 0 {
		return operationstore.ErrIdempotencyConflict
	}
	return err
}

func (s OperationStore) EnqueueCommand(ctx context.Context, v operationstore.QueuedCommand) error {
	if _, err := s.Exec(ctx, `INSERT INTO commands(id,operation_id,workspace_id,node_id,state,payload_type,envelope,idempotency_key,expected_version,traceparent,expires_at,created_at,updated_at,resource_type,resource_key)
		VALUES($1,$2,$3,$4,'queued',$5,$6,$7,$8,$9,$10,$11,$11,$12,$13)`, v.ID, v.OperationID, v.WorkspaceID, v.NodeID, v.PayloadType, v.Envelope, v.IdempotencyKey, v.ExpectedVersion, v.Traceparent, v.ExpiresAt, v.CreatedAt, v.ResourceType, v.ResourceKey); err != nil {
		return fmt.Errorf("insert command: %w", err)
	}
	if _, err := s.Exec(ctx, `INSERT INTO outbox_events(id,command_id,event_type,payload,available_at,created_at)
		VALUES($1,$2,'command.dispatch',$3,$4,$5)`, v.OutboxID, v.ID, v.Envelope, v.AvailableAt, v.CreatedAt); err != nil {
		return fmt.Errorf("insert outbox event: %w", err)
	}
	return s.AppendEvent(ctx, v.EventID, v.OperationID, "queued", v.CreatedAt)
}

func (s OperationStore) AppendEvent(ctx context.Context, id, operation uuid.UUID, state string, at time.Time) error {
	_, err := s.Exec(ctx, `INSERT INTO operation_events(id,operation_id,state,occurred_at)VALUES($1,$2,$3,$4)`, id, operation, state, at)
	return err
}

func (s OperationStore) appendEvent(ctx context.Context, operation uuid.UUID, state string, at time.Time) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return s.AppendEvent(ctx, id, operation, state, at)
}
