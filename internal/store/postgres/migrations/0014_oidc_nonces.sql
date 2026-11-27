-- Remember consumed OIDC nonces until their signed state can no longer be used.
CREATE TABLE IF NOT EXISTS oidc_nonces (
    nonce_digest bytea PRIMARY KEY CHECK (octet_length(nonce_digest) = 32),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oidc_nonces_expiry ON oidc_nonces (expires_at);
