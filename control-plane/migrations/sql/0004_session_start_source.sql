-- +goose Up
-- Keep the reported source (including NULL for old observations), not the
-- quota heuristic. Historical session rows and usage totals are unchanged.
ALTER TABLE node_sessions DROP COLUMN start_estimated;
ALTER TABLE node_sessions RENAME COLUMN reported_start_estimated TO start_estimated;
