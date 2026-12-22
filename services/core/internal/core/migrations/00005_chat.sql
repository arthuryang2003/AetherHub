-- +goose Up
CREATE TABLE core_chat_conversations (
    namespace text NOT NULL,
    id text NOT NULL,
    details jsonb NOT NULL,
    PRIMARY KEY (namespace, id)
);

-- +goose Down
DROP TABLE core_chat_conversations;
