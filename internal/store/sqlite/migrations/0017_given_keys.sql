-- Keys given back after a lost password: each member who gives one keeps their
-- own row, so junk from one member cannot block the real key of another; the
-- client tries every copy. given_by is whoever sealed the copy: the sender at
-- send time, or a member who gave it back.
CREATE TABLE message_keys_new (
    message_id INTEGER NOT NULL REFERENCES messages,
    user_id INTEGER NOT NULL REFERENCES users,
    kid INTEGER NOT NULL REFERENCES user_keys,
    given_by INTEGER NOT NULL REFERENCES users,
    enc TEXT NOT NULL,
    PRIMARY KEY (message_id, user_id, kid, given_by)
) WITHOUT ROWID;
INSERT INTO message_keys_new SELECT k.message_id, k.user_id, k.kid, m.user_id, k.enc
    FROM message_keys k JOIN messages m ON m.id = k.message_id;
DROP TABLE message_keys;
ALTER TABLE message_keys_new RENAME TO message_keys;
CREATE INDEX message_keys_user_idx ON message_keys (user_id, message_id);
-- a closed request stays, so logging in again does not ask for the same kid again
ALTER TABLE key_requests ADD COLUMN closed_at TIMESTAMP;
