-- prefixes up to 8 letters get their own index too. Without it a 5+ letter
-- prefix of a common word merges every matching list before the first row:
-- 68k matches took 34 ms on a Mac (~600 ms on a Pi), 0.2 ms with it.
-- The index is ~37% bigger; longer words still take the slow path.
-- The triggers on messages find the new table by name.
DROP TABLE messages_fts;
CREATE VIRTUAL TABLE messages_fts USING fts5(body, content = 'messages', content_rowid = 'id', prefix = '2 3 4 5 6 7 8', detail = none);
INSERT INTO messages_fts (messages_fts) VALUES ('rebuild');
