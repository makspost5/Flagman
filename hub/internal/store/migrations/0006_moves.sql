-- Moves from the web and the history of items (docs/hub/protocol.md, "Moves from the web").

-- A move entry keeps the change it asks for, as JSON set by the hub:
-- {"from": {"status": "doing", "stage": 1}, "to": {"status": "done", "stage": 2}, "rev": 8}.
-- NULL in every other kind. Hiding a move drops its body and keeps this.
ALTER TABLE entries ADD COLUMN move TEXT;

-- The moves of each item, newest last: GET snapshot reads where each item's newest move
-- stands, and each stored snapshot looks for the move a change was asked by. Queries must
-- spell kind = 'move' as a literal for SQLite to use this partial index.
CREATE INDEX entries_moves ON entries (graph_id, item, seq) WHERE kind = 'move';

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

-- The rev from which the history of the graph's items is complete: a graph published before
-- this migration has changes only after its rev of the moment; one published later has all of
-- them, from its first rev. A move based on a snapshot older than this is refused, as the hub
-- cannot tell whether its item changed since.
ALTER TABLE graphs ADD COLUMN history_from INTEGER NOT NULL DEFAULT 1;
UPDATE graphs SET history_from = rev;
