CREATE TABLE workspaces (
    name       text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO workspaces (name) VALUES ('default');

-- One table for every kind of entity. References between entities are names in
-- the document: the compiler checks them before each commit (see ADR 0003).
CREATE TABLE entities (
    id         uuid PRIMARY KEY,
    workspace  text NOT NULL REFERENCES workspaces (name),
    kind       text NOT NULL,
    name       text NOT NULL,
    spec       jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace, kind, name)
);

CREATE SEQUENCE snapshot_version;

CREATE TABLE snapshots (
    version    bigint PRIMARY KEY,
    body       bytea NOT NULL,
    signature  bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE data_planes (
    name             text PRIMARY KEY,
    agent_version    text NOT NULL,
    snapshot_version bigint NOT NULL,
    last_error       text NOT NULL DEFAULT '',
    status           jsonb NOT NULL DEFAULT '{}',
    first_seen_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at     timestamptz NOT NULL DEFAULT now()
);
