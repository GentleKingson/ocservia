-- +goose Up
CREATE INDEX nodes_workspace_name_page_idx ON nodes (workspace_id, lower(name), id);
CREATE INDEX node_sessions_connected_page_idx ON node_sessions (node_id, connected_at DESC, session_id DESC);
DROP INDEX node_sessions_observed_idx;
