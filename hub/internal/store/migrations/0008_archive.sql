-- Keep both catalog views ordered without walking the other one's rows.
ALTER TABLE graphs ADD COLUMN archived INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0,1));
ALTER TABLE graphs ADD COLUMN completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0,1));
UPDATE graphs SET completed=1 WHERE id IN (SELECT graph_id FROM graph_catalog WHERE total>0 AND done=total);
DROP INDEX graphs_latest;
DROP INDEX graphs_mine_latest;
DROP INDEX catalog_waiting;
CREATE INDEX graphs_latest ON graphs(archived, updated_at DESC, id);
CREATE INDEX graphs_mine_latest ON graphs(archived, owner_id, updated_at DESC, id);
CREATE INDEX graphs_open ON graphs(archived, updated_at DESC, id) WHERE completed=0;
CREATE INDEX graphs_mine_open ON graphs(archived, owner_id, updated_at DESC, id) WHERE completed=0;
-- The wait map has one key per wait-me item and is stored as compact JSON.
CREATE INDEX graphs_waiting ON graphs(archived, updated_at DESC, id) WHERE waits <> '{}';

-- Each revision can be read independently. Packed rows have an empty text body.
ALTER TABLE snapshots ADD COLUMN packed BLOB;
