-- +goose Up
-- Stop the previous Controller before upgrading. Hold the authority tables
-- stable from validation through removal of the redundant binding.
LOCK TABLE workspaces, identities, local_credentials, local_auth_bootstrap, workspace_admins, auth_sessions IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF (SELECT count(*) FROM (SELECT 1 FROM workspaces LIMIT 2) AS candidates) > 1 THEN
        RAISE EXCEPTION 'multiple workspaces: single administrator migration requires manual reconciliation';
    END IF;

    IF EXISTS (
        SELECT 1 FROM workspace_admins a LEFT JOIN local_auth_bootstrap b USING (identity_id, workspace_id)
        WHERE b.identity_id IS NULL
    ) OR EXISTS (
        SELECT 1 FROM local_auth_bootstrap b
        LEFT JOIN workspace_admins a USING (identity_id, workspace_id)
        JOIN identities i ON i.id = b.identity_id
        LEFT JOIN local_credentials c ON c.identity_id = i.id AND c.username = i.subject
        WHERE a.identity_id IS NULL OR i.issuer <> 'local' OR c.identity_id IS NULL
    ) OR EXISTS (
        SELECT 1 FROM identities i LEFT JOIN local_auth_bootstrap b ON b.identity_id = i.id
        WHERE i.issuer = 'local' AND b.identity_id IS NULL
    ) OR EXISTS (
        SELECT 1 FROM local_credentials c LEFT JOIN local_auth_bootstrap b USING (identity_id)
        WHERE b.identity_id IS NULL
    ) THEN
        RAISE EXCEPTION 'inconsistent local administrator binding: reconcile bootstrap, membership, and credential records before migrating';
    END IF;
END;
$$;
-- +goose StatementEnd

-- Preserve session IDs and emergency markers for historical evidence.
UPDATE auth_sessions s SET revoked_at = statement_timestamp()
FROM identities i
WHERE i.id = s.identity_id AND s.revoked_at IS NULL
  AND (s.break_glass OR i.issuer = 'break-glass');

ALTER TABLE auth_sessions ADD CONSTRAINT auth_sessions_retired_break_glass_check
    CHECK (NOT break_glass OR revoked_at IS NOT NULL);

COMMENT ON TABLE local_auth_bootstrap IS 'Sole local administrator and management workspace binding. Never cleared by password changes.';
COMMENT ON TABLE break_glass_uses IS 'Historical emergency access evidence; not consulted for authentication.';
DROP TABLE workspace_admins;
