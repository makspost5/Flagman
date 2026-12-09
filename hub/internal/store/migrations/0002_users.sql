-- People who signed in, and their browser sessions. The hub never stores passwords: people
-- sign in through the company's identity provider, a trusted proxy or, in an emergency, the
-- local admin password from the settings.
--
-- A person is known by where they signed in (issuer) and who they are there (subject):
--   issuer  = the OIDC issuer URL, 'proxy' for the trusted header, 'local' for the emergency admin
--   subject = the OIDC "sub" claim, the proxy's user header, 'admin'
-- login is the short name shown as @login. It is given once, at the first sign-in, and kept.
-- role is set again at every sign-in from FLAGMAN_HUB_ADMINS and FLAGMAN_HUB_ADMIN_GROUPS.
CREATE TABLE users (
    id           TEXT PRIMARY KEY,
    issuer       TEXT NOT NULL,
    subject      TEXT NOT NULL,
    login        TEXT NOT NULL UNIQUE,
    name         TEXT,
    role         TEXT NOT NULL CHECK (role IN ('member', 'admin')),
    created_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    UNIQUE (issuer, subject)
) STRICT;

-- A browser session. The cookie holds a random token; only its SHA-256 is stored.
CREATE TABLE web_sessions (
    token_hash BLOB PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
) STRICT;

CREATE INDEX web_sessions_user ON web_sessions (user_id);
CREATE INDEX web_sessions_expires ON web_sessions (expires_at);
