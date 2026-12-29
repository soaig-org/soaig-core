-- Who signs the certificates of the clients of a workspace, in PEM. Null accepts everyone.
ALTER TABLE workspaces ADD COLUMN client_authorities text;

-- 'server' for the hosts of the workspace, 'client' for what the gateways show to services.
ALTER TABLE certificates ADD COLUMN purpose text NOT NULL DEFAULT 'server' CHECK (purpose IN ('server', 'client'));
