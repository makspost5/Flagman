-- Moves from the web and the history of items (docs/hub/protocol.md, "Moves from the web").

-- A move entry keeps the change it asks for, as JSON set by the hub:
-- {"from": {"status": "doing", "stage": 1}, "to": {"status": "done", "stage": 2}, "rev": 8}.
-- NULL in every other kind. Hiding a move drops its body and keeps this.
ALTER TABLE entries ADD COLUMN move TEXT;

-- When the status or stage of an item changed: one row for each item that differs between a
-- snapshot the hub stored with PUT and the one before it. from_* are NULL for an item that
-- appeared, to_* for one that went. by_id is the author of the move the change matched
-- (move_seq is its seq), or else the graph's owner.
CREATE TABLE item_changes (
    graph_id    TEXT NOT NULL REFERENCES graphs (id) ON DELETE CASCADE,
    item        TEXT NOT NULL,
    rev         INTEGER NOT NULL,
    at          TEXT NOT NULL,
    from_status TEXT,
    from_stage  INTEGER,
    to_status   TEXT,
    to_stage    INTEGER,
    by_id       TEXT NOT NULL REFERENCES users (id),
    move_seq    INTEGER,
    PRIMARY KEY (graph_id, item, rev)
) STRICT;

CREATE INDEX item_changes_move ON item_changes (graph_id, move_seq) WHERE move_seq IS NOT NULL;
