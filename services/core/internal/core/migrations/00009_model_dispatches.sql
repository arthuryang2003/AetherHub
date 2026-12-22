-- +goose Up
-- No prompt, completion, provider credential, URL, auth token or raw
-- idempotency key is retained. Do not FK to a registry service: deletion
-- or re-creation must never erase its already-spent admission fence.
CREATE TABLE core_model_dispatches (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    tenant_id text NOT NULL CHECK (length(tenant_id) BETWEEN 1 AND 256),
    owner_id text NOT NULL CHECK (length(owner_id) BETWEEN 1 AND 256),
    key_digest text NOT NULL CHECK (key_digest ~ '^[0-9a-f]{64}$'),
    issued_at timestamptz NOT NULL,
    admitted_at timestamptz NOT NULL,
    service_id text NOT NULL CHECK (service_id ~ '^ms_[0-9a-f]{48}$'),
    model_id text NOT NULL CHECK (model_id ~ '^mm_[0-9a-f]{48}$'),
    service_revision bigint NOT NULL CHECK (service_revision BETWEEN 1 AND 9007199254740991),
    credential_revision bigint NOT NULL CHECK (credential_revision BETWEEN 1 AND service_revision),
    purpose text NOT NULL CHECK (purpose IN ('inference_test', 'chat', 'copy', 'livetalking_text')),
    state text NOT NULL DEFAULT 'admitted' CHECK (state IN ('admitted','confirmed','unknown')),
    finished_at timestamptz,
    input_tokens integer,
    output_tokens integer,
    PRIMARY KEY (namespace, tenant_id, owner_id, key_digest),
    CHECK (issued_at BETWEEN admitted_at - interval '24 hours' AND admitted_at + interval '5 minutes'),
    CHECK ((state = 'admitted' AND finished_at IS NULL) OR (state <> 'admitted' AND finished_at >= admitted_at AND finished_at IS NOT NULL)),
    CHECK (num_nulls(input_tokens, output_tokens) = 2 OR
        (num_nulls(input_tokens, output_tokens) = 0 AND state = 'confirmed' AND input_tokens BETWEEN 0 AND 1000000 AND output_tokens BETWEEN 0 AND 600))
);
CREATE INDEX core_model_dispatches_recent ON core_model_dispatches(namespace, admitted_at DESC);
CREATE INDEX core_model_dispatches_usage ON core_model_dispatches(namespace, tenant_id, owner_id, service_id, finished_at DESC)
    WHERE state = 'confirmed' AND input_tokens IS NOT NULL;

-- +goose Down
-- Never run down for deployment rollback; admitted keys must remain recorded.
DROP TABLE core_model_dispatches;
