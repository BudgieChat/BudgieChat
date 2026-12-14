-- Box keys turn X-Wing (ML-KEM-768 + X25519). Old encrypted dm messages and
-- every key pair go: nothing opens them any more. Accounts, channels and plain
-- messages stay. Passwords are cleared like 0012 did, since a key pair is made
-- when a password is set: everyone gets a reset link (chat reset-link <email>).
-- A message key no longer has a copy per member: each sender seals one epoch key
-- per dm and member list (epochs, epoch_keys); messages point at their epoch.
CREATE TEMP TABLE gone AS SELECT id, channel_id, parent_id FROM messages WHERE e2e IS NOT NULL;

-- the hourly cleanup frees unattached files after a day, bytes and quota too
UPDATE files SET message_id = NULL WHERE message_id IN (SELECT id FROM gone);

UPDATE messages SET deleted_at = CAST(unixepoch('subsec') * 1000 AS INTEGER), body = '', e2e = NULL
    WHERE id IN (SELECT id FROM gone) AND deleted_at IS NULL;
UPDATE messages SET e2e = NULL WHERE id IN (SELECT id FROM gone);
DELETE FROM mentions WHERE message_id IN (SELECT id FROM gone);
DELETE FROM reactions WHERE message_id IN (SELECT id FROM gone);
DELETE FROM pinned_messages WHERE message_id IN (SELECT id FROM gone);
DELETE FROM notify_jobs WHERE last_message_id IN (SELECT id FROM gone);

-- threads count live replies, as Delete keeps them
UPDATE threads SET
    reply_count = (SELECT count(*) FROM messages m WHERE m.parent_id = threads.root_id AND m.deleted_at IS NULL),
    last_reply_id = coalesce((SELECT max(m.id) FROM messages m WHERE m.parent_id = threads.root_id AND m.deleted_at IS NULL), last_reply_id),
    last_reply_at = coalesce((SELECT m.created_at FROM messages m WHERE m.parent_id = threads.root_id AND m.deleted_at IS NULL
        ORDER BY m.id DESC LIMIT 1), last_reply_at)
    WHERE root_id IN (SELECT parent_id FROM gone WHERE parent_id IS NOT NULL);
DELETE FROM threads WHERE reply_count <= 0 AND root_id IN (SELECT parent_id FROM gone WHERE parent_id IS NOT NULL);
UPDATE thread_follows SET unread = last_read_id < coalesce((SELECT last_reply_id FROM threads t WHERE t.root_id = thread_follows.root_id), 0)
    WHERE unread AND root_id IN (SELECT parent_id FROM gone WHERE parent_id IS NOT NULL);

-- every client starts again from a full load: no old message stays in a cache
DELETE FROM changes;

DROP INDEX message_keys_user_idx;
DROP TABLE message_keys;
DELETE FROM key_requests;
DELETE FROM user_keys;
UPDATE users SET pins = NULL, password_hash = '', reset_hash = NULL, reset_until = NULL;
DELETE FROM sessions;

DROP TABLE gone;

-- rowid tables: a 1192 byte blob in a WITHOUT ROWID row spills to an overflow page
CREATE TABLE epochs (
    id INTEGER PRIMARY KEY,
    channel_id INTEGER NOT NULL REFERENCES channels,
    sender_id INTEGER NOT NULL REFERENCES users,
    eid BLOB NOT NULL CHECK (length(eid) = 32),
    roster TEXT NOT NULL, -- "1:41,8:52", by user id
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    UNIQUE (channel_id, sender_id, eid)
);
CREATE TABLE epoch_keys (
    epoch_id INTEGER NOT NULL REFERENCES epochs,
    user_id INTEGER NOT NULL REFERENCES users,
    kid INTEGER NOT NULL REFERENCES user_keys,
    given_by INTEGER NOT NULL REFERENCES users, -- the sender when it opened, else whoever gave it back
    enc BLOB NOT NULL CHECK (length(enc) = 1192),
    UNIQUE (epoch_id, user_id, kid, given_by)
);
-- the epoch of an encrypted message, so lists show only epochs some message uses
ALTER TABLE messages ADD COLUMN epoch_id INTEGER REFERENCES epochs;
