-- The authority that signs the certificates of the clients of a workspace. The clients must
-- show one only once workspaces.client_authorities names it.
CREATE TABLE client_issuers (
    workspace         text PRIMARY KEY REFERENCES workspaces (name) ON DELETE CASCADE,
    -- PEM.
    certificate       text NOT NULL,
    -- Encrypted with a key that is not in the database, see internal/keyring.
    private_key       bytea NOT NULL,
    not_after         timestamptz NOT NULL,
    -- What it revoked, in PEM. Null while it revoked nothing.
    revocations       text,
    -- Number of the last list.
    revocation_number bigint NOT NULL DEFAULT 0
);

-- What the authorities signed, without the private keys, which nobody keeps.
CREATE TABLE client_certificates (
    workspace  text NOT NULL REFERENCES client_issuers (workspace) ON DELETE CASCADE,
    -- In hexadecimal.
    serial     text NOT NULL,
    name       text NOT NULL,
    not_before timestamptz NOT NULL,
    not_after  timestamptz NOT NULL,
    created_by text NOT NULL,
    revoked_at timestamptz,
    PRIMARY KEY (workspace, serial)
);

-- The certificates, in PEM, of the authorities that were replaced or deleted, with their
-- workspace or not. Nothing knows any more what they revoked: no workspace may use them again.
CREATE TABLE retired_client_issuers (
    certificate text NOT NULL,
    retired_at  timestamptz NOT NULL DEFAULT now()
);
