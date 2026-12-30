-- The services whose server asks for its certificates itself, with ACME.
CREATE TABLE server_renewals (
    -- What the server gives to say which service it serves (external account binding).
    key_id       text PRIMARY KEY,
    service      uuid NOT NULL UNIQUE REFERENCES entities (id) ON DELETE CASCADE,
    -- The secret that goes with it. Encrypted with a key that is not in the database, see
    -- internal/keyring.
    private_key  bytea NOT NULL,
    created_by   text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    -- When the control plane last signed a certificate for it.
    last_used_at timestamptz
);

-- The keys of the ACME clients that proved that they know the secret.
CREATE TABLE renewal_accounts (
    renewal    text NOT NULL REFERENCES server_renewals (key_id) ON DELETE CASCADE,
    -- Of the public key, see RFC 7638.
    thumbprint text NOT NULL,
    -- JWK.
    public_key bytea NOT NULL,
    PRIMARY KEY (renewal, thumbprint)
);

-- What they asked for. Kept for a day.
CREATE TABLE renewal_orders (
    id          text PRIMARY KEY,
    renewal     text NOT NULL,
    thumbprint  text NOT NULL,
    host        text NOT NULL,
    expires_at  timestamptz NOT NULL,
    -- PEM, with the authority. Null until the control plane signs.
    certificate text,
    FOREIGN KEY (renewal, thumbprint) REFERENCES renewal_accounts ON DELETE CASCADE
);

-- The nonces that came back: none of them works twice.
CREATE TABLE renewal_nonces (
    nonce   text PRIMARY KEY,
    used_at timestamptz NOT NULL DEFAULT now()
);
