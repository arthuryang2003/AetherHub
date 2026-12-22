-- +goose Up
CREATE TABLE core_live_trial (
    namespace text PRIMARY KEY,
    id text NOT NULL UNIQUE,
    details jsonb NOT NULL
);

-- +goose Down
DROP TABLE core_live_trial;
