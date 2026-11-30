-- +goose Up
ALTER TABLE node_sessions
    ALTER COLUMN bytes_in DROP NOT NULL,
    ALTER COLUMN bytes_out DROP NOT NULL,
    ADD COLUMN start_estimated boolean NOT NULL DEFAULT false;

ALTER TABLE vpn_session_history
    ALTER COLUMN bytes_in DROP NOT NULL,
    ALTER COLUMN bytes_out DROP NOT NULL;

ALTER TABLE user_usage_cursors
    ALTER COLUMN rx_bytes DROP NOT NULL,
    ALTER COLUMN tx_bytes DROP NOT NULL,
    ADD COLUMN generation text,
    ADD COLUMN boot_id text,
    ADD COLUMN agent_instance_id uuid;

ALTER TABLE observed_user_usage
    ADD COLUMN rx_observed_at timestamptz,
    ADD COLUMN tx_observed_at timestamptz;
