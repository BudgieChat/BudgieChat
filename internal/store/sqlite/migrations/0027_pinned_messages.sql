-- pinned messages of channels and dms. Deleting the message drops its pin.
CREATE TABLE pinned_messages (
    message_id INTEGER PRIMARY KEY REFERENCES messages ON DELETE CASCADE,
    channel_id INTEGER NOT NULL REFERENCES channels ON DELETE CASCADE,
    pinned_by INTEGER NOT NULL REFERENCES users,
    pinned_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX pinned_messages_channel_idx ON pinned_messages (channel_id, pinned_at);
