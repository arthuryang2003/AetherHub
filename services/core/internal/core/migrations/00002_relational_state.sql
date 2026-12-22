-- +goose Up
-- Namespace rows also act as per-mode transaction locks.
CREATE TABLE core_namespaces (
    namespace text PRIMARY KEY CHECK (namespace IN ('demo', 'private'))
);
CREATE TABLE core_sessions (
    namespace text NOT NULL REFERENCES core_namespaces,
    token_hash text NOT NULL,
    tenant_id text NOT NULL,
    expires_at timestamptz NOT NULL,
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, token_hash)
);
CREATE TABLE core_instances (
    namespace text NOT NULL REFERENCES core_namespaces,
    id text NOT NULL,
    tenant_id text NOT NULL,
    app_id text NOT NULL,
    version text NOT NULL,
    name text NOT NULL,
    product text NOT NULL,
    script text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (namespace, id)
);
CREATE TABLE core_runs (
    namespace text NOT NULL REFERENCES core_namespaces,
    id text NOT NULL,
    tenant_id text NOT NULL,
    instance_id text NOT NULL,
    status text NOT NULL,
    budget bigint NOT NULL,
    spent bigint NOT NULL,
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, id)
);
-- Historical runs can outlive their instance, and initial grant ledger entries need no run.
CREATE TABLE core_idempotency (
    namespace text NOT NULL REFERENCES core_namespaces,
    request_key text NOT NULL,
    run_id text NOT NULL,
    fingerprint text NOT NULL,
    PRIMARY KEY (namespace, request_key)
);
CREATE TABLE core_jobs (
    namespace text NOT NULL REFERENCES core_namespaces,
    job_key text NOT NULL,
    run_id text NOT NULL,
    due_at timestamptz NOT NULL,
    lease_until timestamptz NOT NULL,
    lease text NOT NULL,
    kind text NOT NULL,
    attempts integer NOT NULL,
    PRIMARY KEY (namespace, job_key)
);
CREATE TABLE core_logs (
    namespace text NOT NULL REFERENCES core_namespaces,
    run_id text NOT NULL,
    position integer NOT NULL,
    logged_at timestamptz NOT NULL,
    message text NOT NULL,
    PRIMARY KEY (namespace, run_id, position)
);
CREATE TABLE core_ledger_entries (
    namespace text NOT NULL REFERENCES core_namespaces,
    sequence bigint GENERATED ALWAYS AS IDENTITY,
    tenant_id text NOT NULL,
    run_id text NOT NULL,
    kind text NOT NULL,
    amount bigint NOT NULL CHECK (amount <> 0),
    occurred_at timestamptz NOT NULL,
    submicro_ns smallint NOT NULL CHECK (submicro_ns BETWEEN 0 AND 999),
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, sequence)
);
CREATE INDEX core_ledger_tenant_history ON core_ledger_entries (namespace, tenant_id, sequence);

-- +goose StatementBegin
CREATE FUNCTION core_reject_ledger_rewrite() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'core ledger is append-only' USING ERRCODE = '23514';
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER core_ledger_append_only
    BEFORE UPDATE OR DELETE OR TRUNCATE ON core_ledger_entries
    FOR EACH STATEMENT EXECUTE FUNCTION core_reject_ledger_rewrite();

-- +goose Down
DROP TABLE core_ledger_entries, core_logs, core_jobs, core_idempotency, core_runs, core_instances, core_sessions, core_namespaces;
DROP FUNCTION core_reject_ledger_rewrite();
