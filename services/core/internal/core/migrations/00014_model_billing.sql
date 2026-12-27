-- +goose Up
-- Whole-point rows and their sequence numbers remain intact. NULL projects
-- to legacy amount * 100; a non-NULL value is the exact new amount.
ALTER TABLE core_ledger_entries ADD COLUMN amount_minor bigint;
ALTER TABLE core_ledger_entries DROP CONSTRAINT core_ledger_entries_amount_check;
ALTER TABLE core_ledger_entries ADD CONSTRAINT core_ledger_entries_amount_check CHECK (
    (amount_minor IS NULL AND amount <> 0) OR
    (amount_minor IS NOT NULL AND amount_minor > 0 AND
        amount = CASE WHEN amount_minor % 100 = 0 THEN amount_minor / 100 ELSE 0 END)
);

CREATE TABLE core_model_prices (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    service_id text NOT NULL,
    model_id text NOT NULL,
    price_version bigint NOT NULL CHECK (price_version BETWEEN 1 AND 9007199254740991),
    provider_kind text NOT NULL,
    remote_model text NOT NULL,
    input_minor bigint NOT NULL CHECK (input_minor BETWEEN 0 AND 10000000),
    output_minor bigint NOT NULL CHECK (output_minor BETWEEN 0 AND 10000000),
    daily_requests bigint NOT NULL CHECK (daily_requests BETWEEN 1 AND 10000),
    daily_budget bigint NOT NULL CHECK (daily_budget BETWEEN 1 AND 1000000000),
    PRIMARY KEY (namespace, service_id, model_id, price_version),
    CHECK (input_minor > 0 OR output_minor > 0)
);
CREATE TRIGGER core_model_price_immutable
    BEFORE UPDATE OR DELETE OR TRUNCATE ON core_model_prices
    FOR EACH STATEMENT EXECUTE FUNCTION core_reject_ledger_rewrite();

CREATE TABLE core_model_authorizations (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    id_digest text NOT NULL CHECK (id_digest ~ '^[0-9a-f]{64}$'),
    session_digest text NOT NULL CHECK (session_digest ~ '^[0-9a-f]{64}$'),
    selection_digest text NOT NULL CHECK (selection_digest ~ '^[0-9a-f]{64}$'),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (namespace, id_digest)
);
CREATE INDEX core_model_authorizations_expiry ON core_model_authorizations(namespace, expires_at);
CREATE INDEX core_model_authorizations_session ON core_model_authorizations(namespace, session_digest, expires_at);

ALTER TABLE core_model_dispatches DROP CONSTRAINT core_model_dispatches_check3;
ALTER TABLE core_model_dispatches ADD CONSTRAINT core_model_dispatches_usage_check CHECK (
    num_nulls(input_tokens, output_tokens) = 2 OR
    (num_nulls(input_tokens, output_tokens) = 0 AND state = 'confirmed' AND
        input_tokens BETWEEN 0 AND 1000000 AND output_tokens BETWEEN 0 AND 36864)
);
ALTER TABLE core_model_dispatches
    ADD COLUMN request_digest text CHECK (request_digest ~ '^[0-9a-f]{64}$'),
    ADD COLUMN price_version bigint,
    ADD COLUMN reserved_minor bigint,
    ADD COLUMN charged_minor bigint,
    ADD COLUMN release_at timestamptz,
    ADD COLUMN billing_state text,
    ADD CONSTRAINT core_model_dispatches_price FOREIGN KEY (namespace, service_id, model_id, price_version)
        REFERENCES core_model_prices (namespace, service_id, model_id, price_version),
    ADD CONSTRAINT core_model_dispatches_billing CHECK (
        (price_version IS NULL AND num_nonnulls(reserved_minor, charged_minor, release_at, billing_state) = 0) OR
        (price_version IS NOT NULL AND reserved_minor IS NOT NULL AND reserved_minor BETWEEN 1 AND 1000000000 AND
            release_at IS NOT NULL AND release_at > admitted_at AND request_digest IS NOT NULL AND billing_state IS NOT NULL AND
            ((billing_state = 'pending' AND state = 'admitted' AND charged_minor IS NULL) OR
             (billing_state = 'pending_review' AND state = 'unknown' AND charged_minor IS NULL) OR
             (billing_state = 'settled' AND state = 'confirmed' AND input_tokens IS NOT NULL AND
                 charged_minor IS NOT NULL AND charged_minor BETWEEN 1 AND reserved_minor) OR
             (billing_state = 'released' AND state = 'unknown' AND charged_minor IS NOT NULL AND charged_minor = 0)))
    );
CREATE INDEX core_model_billing_expiry ON core_model_dispatches(namespace, release_at)
    WHERE billing_state IN ('pending','pending_review');
CREATE INDEX core_model_billing_quota ON core_model_dispatches(namespace, tenant_id, owner_id, model_id, admitted_at)
    WHERE price_version IS NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    RAISE EXCEPTION 'Model billing migration is forward-only; preserve the ledger and disable admissions for rollback';
END;
$$;
-- +goose StatementEnd
