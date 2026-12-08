-- +goose Up
-- Run with the old Controller stopped. Retain envelopes, results, and audit
-- records; only conclusively undispatched synthetic commands may be expired.
LOCK TABLE workspaces, commands, operations, outbox_events, command_attempts, node_command_leases, agent_command_results, local_slice_jobs IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM commands c
        LEFT JOIN operations o ON o.id=c.operation_id AND o.command_id=c.id
        LEFT JOIN outbox_events q ON q.command_id=c.id
        WHERE c.payload_type IN ('synthetic_noop','synthetic_echo') AND (
            o.id IS NULL OR o.node_id IS DISTINCT FROM c.node_id OR o.workspace_id<>c.workspace_id
            OR CASE WHEN c.state IN ('succeeded','failed','rejected','expired','rolled_back','superseded')
                THEN o.state<>CASE WHEN c.state='rejected' THEN 'failed' ELSE c.state END
                    OR (q.id IS NOT NULL AND q.published_at IS NULL)
                    OR EXISTS (SELECT 1 FROM command_attempts a WHERE a.command_id=c.id AND a.state='sending')
                    OR EXISTS (SELECT 1 FROM node_command_leases l WHERE l.command_id=c.id)
                ELSE c.state<>'queued' OR o.state<>'queued' OR q.id IS NULL
                    OR q.published_at IS NOT NULL OR q.locked_by IS NOT NULL OR q.attempts<>0
                    OR EXISTS (SELECT 1 FROM command_attempts a WHERE a.command_id=c.id)
                    OR EXISTS (SELECT 1 FROM node_command_leases l WHERE l.command_id=c.id)
                    OR EXISTS (SELECT 1 FROM agent_command_results r WHERE r.command_id=c.id)
                END)
    ) THEN
        RAISE EXCEPTION 'ambiguous synthetic command history: reconcile retired commands before migrating';
    END IF;
    IF EXISTS (
        SELECT 1 FROM local_slice_jobs j JOIN operations o ON o.id=j.operation_id
        JOIN workspaces w ON w.id=o.workspace_id
        WHERE w.slug<>'local-simulator' OR o.command_id IS NULL OR o.node_id IS NULL
            OR (j.dispatched_at IS NOT NULL AND j.attempts=0)
            OR EXISTS (SELECT 1 FROM commands c WHERE c.operation_id=o.id OR c.id=o.command_id)
            OR o.state NOT IN ('queued','dispatched','accepted','running','succeeded','failed','expired','rolled_back','superseded','unknown')
    ) THEN
        RAISE EXCEPTION 'ambiguous local simulation history: reconcile retired jobs before migrating';
    END IF;
END;
$$;
-- +goose StatementEnd

WITH retired AS (
    UPDATE commands SET state='expired',updated_at=statement_timestamp()
    WHERE payload_type IN ('synthetic_noop','synthetic_echo') AND state='queued'
    RETURNING id,operation_id
), stopped AS (
    UPDATE outbox_events q SET published_at=statement_timestamp(),last_error='synthetic command retired before dispatch'
    FROM retired WHERE q.command_id=retired.id RETURNING retired.operation_id
), expired AS (
    UPDATE operations o SET state='expired',version=version+1,updated_at=statement_timestamp(),completed_at=statement_timestamp()
    FROM stopped WHERE o.id=stopped.operation_id RETURNING o.id
)
INSERT INTO operation_events(id,operation_id,state,occurred_at)
SELECT uuidv7(),id,'expired',statement_timestamp() FROM expired;

WITH retired AS (
    UPDATE operations o SET
        state=CASE WHEN o.state='queued' AND j.attempts=0 AND j.dispatched_at IS NULL THEN 'expired' ELSE 'unknown' END,
        completed_at=CASE WHEN o.state='queued' AND j.attempts=0 AND j.dispatched_at IS NULL THEN statement_timestamp() END,
        version=version+1,updated_at=statement_timestamp()
    FROM local_slice_jobs j WHERE o.id=j.operation_id AND o.state IN ('queued','dispatched','accepted','running')
    RETURNING o.id,o.state
)
INSERT INTO operation_events(id,operation_id,state,occurred_at)
SELECT uuidv7(),id,state,statement_timestamp() FROM retired;

ALTER TABLE commands ADD CONSTRAINT commands_retired_synthetic_check
    CHECK (payload_type NOT IN ('synthetic_noop','synthetic_echo') OR state IN ('succeeded','failed','rejected','expired','rolled_back','superseded'));
DROP INDEX local_slice_jobs_dispatch_idx;
COMMENT ON TABLE local_slice_jobs IS 'Historical simulator envelopes and dispatch metadata. No longer used for dispatch.';
