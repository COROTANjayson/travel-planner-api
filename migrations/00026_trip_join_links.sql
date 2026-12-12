-- +goose Up
-- A join link is a shareable code (QR or URL) that grants a role to whoever
-- signs in with a verified email and opens it. The code itself is never
-- stored: only its SHA-256 (token_hash, for lookup) and a random nonce. The
-- code is HMAC(server secret, nonce), so the owner can show the same QR again
-- while a copy of this table alone reveals no usable code. It expires, and it
-- can be reset, which revokes the row.
CREATE TABLE trip_join_links (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trip_id BIGINT NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('editor', 'member', 'viewer')),
    nonce BYTEA NOT NULL CHECK (octet_length(nonce) = 32),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_by_user_id BIGINT NOT NULL REFERENCES users(id),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX trip_join_links_active_idx
    ON trip_join_links (trip_id)
    WHERE revoked_at IS NULL;

-- +goose Down
DROP TABLE trip_join_links;
