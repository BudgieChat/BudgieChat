-- workspaces.relay_secret: the workspace proves itself to the push relay with it.
-- The uid is the first half of the secret's sha256, so the relay can check a push
-- without keeping anything, and knowing a uid gives no way to send in its name.
-- Every uid changes here: the old random ones were already seen by members.
ALTER TABLE workspaces ADD COLUMN relay_secret TEXT NOT NULL DEFAULT '';
UPDATE workspaces SET relay_secret = lower(hex(randomblob(32)));
UPDATE workspaces SET uid = substr(lower(hex(sha256(relay_secret))), 1, 32);
