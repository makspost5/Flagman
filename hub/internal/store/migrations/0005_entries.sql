-- The journal of each graph and the hub's audit log (docs/hub/protocol.md, "Journal
-- entries" and "Hiding").

-- Journal entries. seq counts the entries of a graph from 1; graphs.last_seq is the newest.
-- A hidden entry keeps its row with body NULL and hidden 1: its text is in the audit only.
-- A hide record has kind 'hide', body NULL and reply_to the seq of the entry it hid.
CREATE TABLE entries (
    graph_id   TEXT NOT NULL REFERENCES graphs (id) ON DELETE CASCADE,
    seq        INTEGER NOT NULL,
    item       TEXT,
    kind       TEXT NOT NULL,
    body       TEXT,
    reply_to   INTEGER,
    author_id  TEXT NOT NULL REFERENCES users (id),
    via        TEXT NOT NULL CHECK (via IN ('agent', 'web')),
    created_at TEXT NOT NULL,
    hidden     INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    PRIMARY KEY (graph_id, seq)
) STRICT;

-- The audit log: sign-ins, tokens, roles, publishing, hiding, deleting and exporting. A
-- record stays when its graph or person is gone, so the ids have no foreign keys. details is
-- a JSON object, the same as the record on stdout. private holds what must never reach a log
-- (the text of a hidden entry and the reason): a JSON object, or NULL.
CREATE TABLE audit (
    id       INTEGER PRIMARY KEY,
    at       TEXT NOT NULL,
    event    TEXT NOT NULL,
    user_id  TEXT,
    graph_id TEXT,
    details  TEXT NOT NULL,
    private  TEXT
) STRICT;

CREATE INDEX audit_at ON audit (at);
CREATE INDEX audit_graph ON audit (graph_id) WHERE graph_id IS NOT NULL;
CREATE INDEX audit_user ON audit (user_id) WHERE user_id IS NOT NULL;
