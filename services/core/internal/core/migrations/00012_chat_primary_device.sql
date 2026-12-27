-- +goose Up
CREATE TABLE core_chat_primary_devices (
    namespace text NOT NULL REFERENCES core_namespaces(namespace),
    account_id text NOT NULL,
    node_id text NOT NULL,
    PRIMARY KEY (namespace, account_id)
);

-- +goose Down
DROP TABLE core_chat_primary_devices;
