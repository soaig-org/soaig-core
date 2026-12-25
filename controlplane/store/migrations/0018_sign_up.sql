-- How people create their own account and workspace. A single row.
CREATE TABLE sign_up (
    enabled       boolean NOT NULL DEFAULT false,
    email_domains text[] NOT NULL DEFAULT '{}',
    -- The workspace "shop" serves shop.<host_domain>.
    host_domain   text NOT NULL DEFAULT '',
    -- Those of the new workspaces. NULL: no limit.
    plugins       text[],
    -- The one that serves the new workspaces. NULL: only the gateways without cluster.
    cluster       text REFERENCES clusters (name) ON DELETE SET NULL
);

CREATE UNIQUE INDEX sign_up_single ON sign_up ((true));
INSERT INTO sign_up DEFAULT VALUES;

-- Links that were sent and not used yet.
CREATE TABLE sign_up_requests (
    email        text PRIMARY KEY,
    hash         text NOT NULL UNIQUE,
    requested_at timestamptz NOT NULL DEFAULT now()
);
