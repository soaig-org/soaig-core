-- Certificates that the control plane asks to an authority with ACME, such as Let's Encrypt.
ALTER TABLE workspaces ADD COLUMN automatic_certificates boolean NOT NULL DEFAULT false;

-- Accounts of the control plane, by address of the authority.
CREATE TABLE acme_accounts (
    directory   text PRIMARY KEY,
    -- Encrypted, as the keys of the certificates.
    private_key bytea NOT NULL,
    -- What the gateways answer to the authority. Not a secret.
    thumbprint  text NOT NULL
);

-- One row for each host that wants a certificate, even before it has one.
CREATE TABLE automatic_certificates (
    host        text PRIMARY KEY,
    -- Address of the authority to ask, and of the one that signed the chain.
    directory   text NOT NULL,
    signed_by   text NOT NULL DEFAULT '',
    chain       text,
    private_key bytea,
    -- When to ask for it, or to see whether it must be renewed. The instance that takes a
    -- row moves it forward: another one takes it if this instance stops in the middle.
    next_at     timestamptz NOT NULL DEFAULT now(),
    failures    integer NOT NULL DEFAULT 0,
    problem     text NOT NULL DEFAULT ''
);
