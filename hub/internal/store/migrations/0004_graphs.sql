-- Published graphs and their snapshots. Only the owner's fm writes a snapshot; the hub keeps
-- the snapshots as validated and re-encoded (docs/hub/protocol.md, "Snapshots").
--
-- rev counts the stored snapshots of the graph, from 1. last_seq is the seq of the newest
-- journal entry (the journal comes with #60). waits holds, for every item that is wait-me in
-- the current snapshot, its wait text and wait_since: {"A3": {"wait": "...", "since": 41}}.
CREATE TABLE graphs (
    id              TEXT PRIMARY KEY,
    owner_id        TEXT NOT NULL REFERENCES users (id),
    created_at      TEXT NOT NULL,
    rev             INTEGER NOT NULL,
    updated_at      TEXT NOT NULL,
    owner_synced_at TEXT,
    last_seq        INTEGER NOT NULL DEFAULT 0,
    waits           TEXT NOT NULL DEFAULT '{}'
) STRICT;

CREATE INDEX graphs_owner ON graphs (owner_id);

-- The last snapshots of each graph (at most 200), for the change feed.
CREATE TABLE snapshots (
    graph_id   TEXT NOT NULL REFERENCES graphs (id) ON DELETE CASCADE,
    rev        INTEGER NOT NULL,
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (graph_id, rev)
) STRICT;

-- Answers to requests sent with an Idempotency-Key, kept 7 days, so that a retry after a
-- lost answer creates nothing twice. Only requests that succeeded are kept.
CREATE TABLE idempotency_keys (
    user_id     TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    method      TEXT NOT NULL,
    path        TEXT NOT NULL,
    key         TEXT NOT NULL,
    body_hash   BLOB NOT NULL,
    status      INTEGER NOT NULL,
    location    TEXT,
    response    TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    PRIMARY KEY (user_id, method, path, key)
) STRICT;

CREATE INDEX idempotency_keys_created ON idempotency_keys (created_at);
