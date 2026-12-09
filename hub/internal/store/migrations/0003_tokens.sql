-- fm signs in with the device flow (RFC 8628) and then holds the hub's own tokens. Only the
-- SHA-256 of a device code or token is stored; the values themselves leave the hub once, in
-- the answer to the client.

-- A device sign-in in progress. user_code is what the person types on the /device page: 8
-- letters without the dash, short-lived and usable once, so it is kept as it is.
--   state: pending -> approved -> used, or pending -> denied
-- interval grows by 5 seconds each time the client polls too fast (slow_down).
CREATE TABLE device_codes (
    code_hash    BLOB PRIMARY KEY,
    user_code    TEXT NOT NULL UNIQUE,
    state        TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'denied', 'used')),
    user_id      TEXT REFERENCES users (id) ON DELETE CASCADE,
    client       TEXT,          -- the User-Agent that asked for the code, cleaned and cut
    client_addr  TEXT NOT NULL, -- the address that asked for it
    interval_s   INTEGER NOT NULL,
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_poll_at TEXT
) STRICT;

CREATE INDEX device_codes_expires ON device_codes (expires_at);

-- A sign-in of fm: one refresh token, shown on the web as one line that can be revoked.
-- It stops working at expires_at (90 days after the sign-in), after 30 days without use
-- (last_used_at), or when the row is deleted (revoked).
CREATE TABLE refresh_tokens (
    id           TEXT PRIMARY KEY,
    token_hash   BLOB NOT NULL UNIQUE,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    client       TEXT,
    client_addr  TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    last_used_at TEXT NOT NULL,
    expires_at   TEXT NOT NULL
) STRICT;

CREATE INDEX refresh_tokens_user ON refresh_tokens (user_id);

-- Access tokens live an hour and die with the refresh token they came from.
CREATE TABLE access_tokens (
    token_hash BLOB PRIMARY KEY,
    refresh_id TEXT NOT NULL REFERENCES refresh_tokens (id) ON DELETE CASCADE,
    expires_at TEXT NOT NULL
) STRICT;

CREATE INDEX access_tokens_refresh ON access_tokens (refresh_id);
CREATE INDEX access_tokens_expires ON access_tokens (expires_at);
