# 0097. The gateway chooses the cipher of TLS, and the groups of the key exchange are a setting

## Context

The gateway accepted a list of ciphers, but the client chose among them: the order of `SOAIG_TLS_CIPHERS` meant nothing. The groups of the key exchange were those of OpenSSL, without any setting. The default ones hold the hybrid of X25519 with ML-KEM-768, not the one of P-384 with ML-KEM-1024.

## Decision

- The gateway takes the first cipher of its list that the client has. A client that puts ChaCha20 first gets it: it has no hardware for AES, and both are as strong.
- The default list does not change. AES-128 comes before AES-256, as in the "intermediate" configuration that it comes from. Whoever wants AES-256 first puts it first.
- `SOAIG_TLS_GROUPS` lists the groups. By default, `SecP384r1MLKEM1024` joins those of before, and the groups of finite fields leave: they are slow, and RFC 8446 asks every client of TLS 1.3 to have `secp256r1`.
- A client that has a hybrid group uses it, even when it costs one more round trip, as OpenSSL already did. Among the other groups, the gateway takes the one that the client expects.
- As for the ciphers, the gateway does not start with an unknown or weak group, or when nothing is left for TLS 1.2.

## Consequences

- A client that preferred AES-256 now gets AES-128 by default. Both are safe today.
- A certificate and a key exchange are different things: a gateway that only accepts P-384 for the exchange still serves a certificate of P-256 or RSA.
