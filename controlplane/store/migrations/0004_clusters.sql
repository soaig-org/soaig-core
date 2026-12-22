-- A group of gateways that serve some workspaces.
CREATE TABLE clusters (
    name             text PRIMARY KEY,
    -- Kubernetes accounts of its pods, as "namespace:name".
    service_accounts text[] NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- The reference keeps a workspace that a cluster serves from being deleted.
CREATE TABLE cluster_workspaces (
    cluster   text NOT NULL REFERENCES clusters (name) ON DELETE CASCADE,
    workspace text NOT NULL REFERENCES workspaces (name),
    PRIMARY KEY (cluster, workspace)
);

-- Empty for a gateway that belongs to no cluster.
ALTER TABLE data_planes ADD COLUMN cluster text NOT NULL DEFAULT '';
