-- The authorities that sign the certificates of the services of a workspace: the one that
-- signs now, and the one that it replaced, which the gateways still accept until an
-- administrator removes it.
CREATE TABLE server_issuers (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace         text NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    former            boolean NOT NULL DEFAULT false,
    -- PEM.
    certificate       text NOT NULL,
    -- Encrypted with a key that is not in the database, see internal/keyring. The former
    -- authority needs its own to revoke.
    private_key       bytea NOT NULL,
    not_after         timestamptz NOT NULL,
    -- What it revoked, in PEM. Null while it revoked nothing.
    revocations       text,
    -- Number of the last list.
    revocation_number bigint NOT NULL DEFAULT 0,
    UNIQUE (workspace, former)
);

-- What they signed, without the private keys, which nobody keeps.
CREATE TABLE server_certificates (
    issuer     bigint NOT NULL REFERENCES server_issuers (id) ON DELETE CASCADE,
    -- In hexadecimal.
    serial     text NOT NULL,
    service    text NOT NULL,
    -- The one of the service when the certificate was signed.
    host       text NOT NULL,
    not_before timestamptz NOT NULL,
    not_after  timestamptz NOT NULL,
    created_by text NOT NULL,
    revoked_at timestamptz,
    PRIMARY KEY (issuer, serial)
);

-- The certificates, in PEM, of the authorities that were removed. Nothing knows any more what
-- they revoked: no service may name them again.
CREATE TABLE retired_server_issuers (
    certificate text NOT NULL,
    retired_at  timestamptz NOT NULL DEFAULT now()
);
