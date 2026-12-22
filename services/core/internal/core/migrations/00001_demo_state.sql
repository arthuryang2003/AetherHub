-- +goose Up
CREATE TABLE core_demo_state (
    id smallint PRIMARY KEY CHECK (id = 1),
    document jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object')
);

-- +goose Down
DROP TABLE core_demo_state;
