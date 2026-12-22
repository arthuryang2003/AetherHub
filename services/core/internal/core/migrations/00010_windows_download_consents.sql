-- +goose Up
CREATE TABLE core_windows_download_consents (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    owner_id text NOT NULL CHECK (owner_id <> ''),
    tenant_id text NOT NULL CHECK (tenant_id <> ''),
    package_version text NOT NULL CHECK (package_version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    package_sha256 text NOT NULL CHECK (package_sha256 ~ '^[0-9a-f]{64}$'),
    terms_version text NOT NULL CHECK (terms_version ~ '^[a-z0-9][a-z0-9.-]{0,63}$'),
    terms_sha256 text NOT NULL CHECK (terms_sha256 ~ '^[0-9a-f]{64}$'),
    manifest_sha256 text NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    accepted_at timestamptz NOT NULL,
    PRIMARY KEY (namespace, owner_id, tenant_id, package_version, package_sha256, terms_version, terms_sha256, manifest_sha256)
);

-- +goose Down
DROP TABLE core_windows_download_consents;
