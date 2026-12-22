-- +goose Up
CREATE TABLE core_node_pairings (namespace text NOT NULL, device_tag text NOT NULL, details jsonb NOT NULL, PRIMARY KEY(namespace,device_tag));
CREATE TABLE core_nodes (namespace text NOT NULL, id text NOT NULL, details jsonb NOT NULL, PRIMARY KEY(namespace,id));
CREATE TABLE core_node_tasks (namespace text NOT NULL, id text NOT NULL, details jsonb NOT NULL, PRIMARY KEY(namespace,id));

-- +goose Down
DROP TABLE core_node_tasks, core_nodes, core_node_pairings;
