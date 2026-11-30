-- +goose Up
-- Existing rows did not retain the start source; leave them unknown.
ALTER TABLE vpn_session_history ADD COLUMN start_estimated boolean;
