-- +goose Up
ALTER TABLE nodes DROP CONSTRAINT nodes_workspace_id_name_key;
CREATE UNIQUE INDEX nodes_live_workspace_name_idx ON nodes (workspace_id, name)
    WHERE status <> 'revoked';
