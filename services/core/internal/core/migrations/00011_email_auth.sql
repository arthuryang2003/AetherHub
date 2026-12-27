-- +goose Up
ALTER TABLE core_namespaces DROP CONSTRAINT core_namespaces_namespace_check;
ALTER TABLE core_namespaces ADD CHECK (namespace IN ('demo', 'private', 'email-cookie'));

CREATE TABLE auth_email_identities (
    email text PRIMARY KEY,
    username text NOT NULL UNIQUE,
    tenant_id text NOT NULL,
    created_at timestamptz NOT NULL
);

CREATE TABLE auth_email_challenges (
    id text PRIMARY KEY,
    email text NOT NULL,
    source_tag text NOT NULL,
    code_tag text NOT NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    attempts smallint NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    delivery text NOT NULL CHECK (delivery IN ('pending', 'accepted', 'unknown', 'failed', 'failed_hidden', 'suppressed')),
    invalidated_at timestamptz,
    used_at timestamptz
);
CREATE INDEX auth_email_challenges_email_time ON auth_email_challenges (email, created_at DESC);
CREATE INDEX auth_email_challenges_source_time ON auth_email_challenges (source_tag, created_at DESC);
CREATE INDEX auth_email_challenges_time ON auth_email_challenges (created_at);

-- +goose Down
-- An initialized email-cookie namespace blocks an in-place downgrade.
ALTER TABLE core_namespaces DROP CONSTRAINT core_namespaces_namespace_check;
ALTER TABLE core_namespaces ADD CHECK (namespace IN ('demo', 'private'));
DROP TABLE auth_email_challenges, auth_email_identities;
