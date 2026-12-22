-- +goose Up
CREATE TABLE core_model_services (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    id text NOT NULL CHECK (id <> ''),
    scope_kind text NOT NULL CHECK (scope_kind IN ('personal', 'platform')),
    owner_id text NOT NULL CHECK (owner_id <> ''),
    tenant_id text NOT NULL CHECK (tenant_id <> ''),
    revision bigint NOT NULL CHECK (revision > 0),
    credential_revision bigint NOT NULL CHECK (credential_revision >= 0),
    credential_envelope bytea,
    details jsonb NOT NULL CHECK (jsonb_typeof(details) = 'object'),
    PRIMARY KEY (namespace, id),
    UNIQUE (namespace, id, scope_kind, owner_id, tenant_id),
    CHECK ((credential_revision = 0 AND credential_envelope IS NULL)
        OR (credential_revision > 0 AND credential_envelope IS NOT NULL AND octet_length(credential_envelope) BETWEEN 29 AND 8220))
);

CREATE TABLE core_model_service_defaults (
    namespace text NOT NULL,
    scope_kind text NOT NULL,
    owner_id text NOT NULL,
    tenant_id text NOT NULL,
    service_id text NOT NULL,
    model_id text NOT NULL CHECK (model_id <> ''),
    PRIMARY KEY (namespace, scope_kind, owner_id, tenant_id),
    FOREIGN KEY (namespace, service_id, scope_kind, owner_id, tenant_id)
        REFERENCES core_model_services(namespace, id, scope_kind, owner_id, tenant_id) DEFERRABLE INITIALLY DEFERRED
);

-- +goose Down
-- Older control-plane binaries can run without reverting this additive schema.
-- Preserve account, wallet, chat and registry data during a binary-only rollback.
DROP TABLE core_model_service_defaults, core_model_services;
