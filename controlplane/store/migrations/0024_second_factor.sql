-- What people prove after their password. Empty: nothing. A single row.
CREATE TABLE second_factor (
    methods text[] NOT NULL DEFAULT '{}'
);

CREATE UNIQUE INDEX second_factor_single ON second_factor ((true));
INSERT INTO second_factor DEFAULT VALUES;

-- The authenticator application of a user.
CREATE TABLE authenticators (
    user_name      text PRIMARY KEY REFERENCES users (name) ON DELETE CASCADE,
    -- What the application shares with the control plane, encrypted.
    private_key    bytea NOT NULL,
    -- The one of the last code: a code works once.
    last_step      bigint NOT NULL,
    -- Hashes of the codes that replace the application, each one once.
    recovery_codes text[] NOT NULL
);

-- People whose password is right, until they give their code.
CREATE TABLE challenges (
    hash        text PRIMARY KEY,
    user_name   text NOT NULL REFERENCES users (name) ON DELETE CASCADE,
    -- Hash of the code that was sent by email, with the challenge itself. NULL: the code comes from an application.
    email_proof text,
    -- The application to add, encrypted. NULL: the user already has one.
    private_key bytea,
    expires_at  timestamptz NOT NULL
);

-- Wrong codes in a row, and until when no other is read.
ALTER TABLE users ADD COLUMN wrong_codes integer NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN codes_after timestamptz NOT NULL DEFAULT now();
