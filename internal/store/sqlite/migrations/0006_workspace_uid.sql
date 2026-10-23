-- workspaces.uid: a random id that pushes carry, so an app with accounts on
-- several servers can tell whose push it is. The integer id cannot: every
-- server has a workspace 1.
ALTER TABLE workspaces ADD COLUMN uid TEXT NOT NULL DEFAULT '';
UPDATE workspaces SET uid = lower(hex(randomblob(16)));
