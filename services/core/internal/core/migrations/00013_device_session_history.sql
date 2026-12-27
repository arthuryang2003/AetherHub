-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF current_database() = 'aetherhub_v2' THEN
        CREATE TABLE core_device_session_history (
            session_id text COLLATE "C" PRIMARY KEY CHECK (session_id ~ '^aps_[0-9a-f]{32}$'),
            tenant_id text NOT NULL,
            account_id text NOT NULL,
            created_at timestamptz NOT NULL,
            updated_at timestamptz NOT NULL,
            started_at timestamptz,
            stopped_at timestamptz,
            released_at timestamptz,
            status text NOT NULL CHECK (status IN ('PENDING', 'STARTING', 'READY', 'STOPPED', 'FAILED')),
            release text NOT NULL CHECK (release IN ('not_claimed', 'pending', 'unconfirmed', 'confirmed')),
            revision bigint NOT NULL CHECK (revision > 0),
            CHECK ((status IN ('STOPPED', 'FAILED')) = (stopped_at IS NOT NULL)),
            CHECK ((release = 'confirmed') = (released_at IS NOT NULL))
        );
        CREATE INDEX core_device_session_history_account
            ON core_device_session_history (tenant_id, account_id, created_at DESC, session_id);
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF current_database() = 'aetherhub_v2' THEN
        DROP TABLE core_device_session_history;
    END IF;
END
$$;
-- +goose StatementEnd
