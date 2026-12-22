-- +goose Up
CREATE TABLE core_registered_accounts (
    namespace text NOT NULL,
    username text NOT NULL,
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, username)
);
CREATE TABLE core_wallet_codes (
    namespace text NOT NULL,
    code_hash text NOT NULL,
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, code_hash)
);

-- +goose Down
DROP TABLE core_wallet_codes, core_registered_accounts;
