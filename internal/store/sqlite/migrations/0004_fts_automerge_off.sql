-- every message is its own transaction and so its own b-tree in the search index.
-- With automerge an insert now and then stops to merge them, inside the writer's
-- transaction: 1-3 s on a Pi, every write waits. Store.MergeSearch does that work
-- in small steps beside the writes instead. crisismerge (16 b-trees on a level)
-- stays as a safety net if MergeSearch falls behind.
INSERT INTO messages_fts (messages_fts, rank) VALUES ('automerge', 0);
