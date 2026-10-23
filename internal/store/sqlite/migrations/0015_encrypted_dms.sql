-- Encrypted direct messages. A dm turns encrypted with its first encrypted
-- message and stays so.
ALTER TABLE channels ADD COLUMN encrypted BOOLEAN NOT NULL DEFAULT 0;
-- {"v","kid","nonce","ct","sig"} of an encrypted message, without its keys; the body is ''
ALTER TABLE messages ADD COLUMN e2e TEXT;
-- each member's copy of a message's key, sealed to one of their box keys (base64)
CREATE TABLE message_keys (
    message_id INTEGER NOT NULL REFERENCES messages,
    user_id INTEGER NOT NULL REFERENCES users,
    kid INTEGER NOT NULL REFERENCES user_keys,
    enc TEXT NOT NULL,
    PRIMARY KEY (message_id, user_id, kid)
) WITHOUT ROWID;
-- the keys a user pinned and verified, sealed by their own client
ALTER TABLE users ADD COLUMN pins TEXT;
