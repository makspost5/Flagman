-- Refresh tokens rotate: each refresh gives the sign-in a new token (protocol.md, "Refresh").
-- The hashes of the tokens a sign-in had before stay here while the sign-in lives. One of them
-- coming back later than a minute after it was replaced means a copy of the sign-in is in
-- other hands, and the hub ends the sign-in.
CREATE TABLE refresh_used (
    token_hash BLOB PRIMARY KEY,
    refresh_id TEXT NOT NULL REFERENCES refresh_tokens (id) ON DELETE CASCADE,
    used_at    TEXT NOT NULL
) STRICT;

CREATE INDEX refresh_used_refresh ON refresh_used (refresh_id);
