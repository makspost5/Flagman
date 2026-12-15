-- One compact row per graph. Before accepting requests, the hub fills in any
-- missing rows from the current snapshots, including after an interrupted upgrade.
CREATE TABLE graph_catalog (
    graph_id TEXT PRIMARY KEY REFERENCES graphs(id) ON DELETE CASCADE,
    task_key TEXT,
    title    TEXT,
    search   TEXT NOT NULL,
    total    INTEGER NOT NULL,
    done     INTEGER NOT NULL,
    waiting  INTEGER NOT NULL,
    drawing  TEXT NOT NULL,
    notes    INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX graphs_latest ON graphs(updated_at DESC, id);
CREATE INDEX graphs_mine_latest ON graphs(owner_id, updated_at DESC, id);
CREATE INDEX catalog_waiting ON graph_catalog(graph_id) WHERE waiting > 0;
