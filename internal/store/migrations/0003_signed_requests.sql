-- Signed requests (task 19). A caller may have an Ed25519 public key (raw 32
-- bytes, base64) beside or instead of a bearer token. Nonces of accepted signed
-- requests are kept until they expire, so a replay is refused even across
-- restarts.
ALTER TABLE callers ADD COLUMN public_key TEXT CHECK (public_key IS NULL OR length(public_key) = 44);
CREATE UNIQUE INDEX callers_public_key ON callers(public_key) WHERE public_key IS NOT NULL;

CREATE TABLE request_nonces (
    caller_id  TEXT NOT NULL,
    nonce      TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    PRIMARY KEY (caller_id, nonce)
);
CREATE INDEX request_nonces_expiry ON request_nonces(expires_at);
