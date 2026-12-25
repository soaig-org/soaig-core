-- What the SIEM received last. Without a row, nothing was ever sent.
CREATE TABLE forward_cursor (
    audit   bigint NOT NULL,
    problem bigint NOT NULL
);

-- People who signed in, until the SIEM knows it. Only filled when there is one.
CREATE TABLE sign_ins (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at        timestamptz NOT NULL,
    user_name text NOT NULL,
    method    text NOT NULL,
    client    text NOT NULL
);
