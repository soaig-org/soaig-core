-- Public certificates of the workspaces.
CREATE TABLE certificates (
    workspace   text NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    name        text NOT NULL,
    -- PEM, with the certificates of the authority.
    chain       text NOT NULL,
    -- Encrypted with a key that is not in the database, see internal/keyring.
    private_key bytea NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace, name)
);
