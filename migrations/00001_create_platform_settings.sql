-- +goose Up
CREATE SCHEMA IF NOT EXISTS platform;

CREATE TABLE platform.settings (
    key         TEXT PRIMARY KEY,
    value       JSONB NOT NULL,
    description TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS platform.settings;
DROP SCHEMA IF EXISTS platform;
