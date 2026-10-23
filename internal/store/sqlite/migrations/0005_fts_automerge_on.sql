-- automerge 4: inserts merge the search index themselves. Merging it in
-- background steps (0004) held the single writer longer on a Pi: send p95
-- ~60 ms -> ~105 ms, 300 ms+ requests 0.34% -> 0.75%, 1 s+ stalls the same.
INSERT INTO messages_fts (messages_fts, rank) VALUES ('automerge', 4);
