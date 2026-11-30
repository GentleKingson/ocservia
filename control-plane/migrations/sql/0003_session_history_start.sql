-- +goose Up
-- Existing rows did not retain the start source; leave them unknown.
ALTER TABLE node_sessions ADD COLUMN reported_start_estimated boolean;
ALTER TABLE vpn_session_history ADD COLUMN start_estimated boolean;
