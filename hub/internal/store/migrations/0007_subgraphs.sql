-- Links from an item of one graph to another graph (subgraphs). The rows follow the parent's
-- current snapshot: each write of a snapshot replaces them. child_id has no foreign key: a link
-- to a graph that is gone or never existed is kept, and the page shows it as missing.
CREATE TABLE subgraph_links (
    parent_id TEXT NOT NULL REFERENCES graphs (id) ON DELETE CASCADE,
    item_id   TEXT NOT NULL,
    child_id  TEXT NOT NULL,
    PRIMARY KEY (parent_id, item_id)
) STRICT;

CREATE INDEX subgraph_links_child ON subgraph_links (child_id);
