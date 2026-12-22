-- +goose Up
-- The primary key is the per-environment single acceptance slot. Never delete
-- a row when a task expires, fails, stops, or completes.
CREATE TABLE core_gpu_reservation (
    namespace text PRIMARY KEY REFERENCES core_namespaces,
    id text NOT NULL,
    tenant_id text NOT NULL,
    operator_username text NOT NULL,
    status text NOT NULL CHECK (status IN ('RESERVED','CLAIMED','DISPATCHED','STOPPING','CANCELED','EXPIRED','SUCCEEDED','STOPPED','RECONCILING')),
    details jsonb NOT NULL CHECK (jsonb_typeof(details) = 'object')
);

-- +goose Down
DROP TABLE core_gpu_reservation;
