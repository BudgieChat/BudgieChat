-- Getting old messages back after a lost password: someone who reset asks the
-- other members of an encrypted dm to seal the old message keys to their new
-- kid. One open request per dm and person.
CREATE TABLE key_requests (
    channel_id INTEGER NOT NULL REFERENCES channels,
    user_id INTEGER NOT NULL REFERENCES users,
    kid INTEGER NOT NULL REFERENCES user_keys,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (channel_id, user_id)
) WITHOUT ROWID;
-- a member's keys of a dm, in message order, for the pages they seal again
CREATE INDEX message_keys_user_idx ON message_keys (user_id, message_id);
