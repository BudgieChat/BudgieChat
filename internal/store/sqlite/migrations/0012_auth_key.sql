-- Clients send auth_key, a key derived from the password, instead of the password.
-- password_hash becomes "v1$<salt>$<sha256 of auth_key>"; the old bcrypt hashes
-- cannot check it, so every account gets a reset link (chat reset-link <email>).
UPDATE users SET password_hash = '';
DELETE FROM sessions;
-- sha-256 of a one time reset token and when it stops working
ALTER TABLE users ADD COLUMN reset_hash BLOB;
ALTER TABLE users ADD COLUMN reset_until TIMESTAMP;
-- keys the stable fake salts prelogin gives unknown emails
ALTER TABLE workspaces ADD COLUMN secret TEXT NOT NULL DEFAULT '';
UPDATE workspaces SET secret = lower(hex(randomblob(32)));
-- Each user's key pairs, base64. Rows are never deleted; a new key is a new row
-- and its id is the kid. locked is both secret keys sealed with the key the
-- current password gives; null when no password of now opens it.
CREATE TABLE user_keys (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    box TEXT NOT NULL,
    sign TEXT NOT NULL,
    locked TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX user_keys_user_idx ON user_keys (user_id, id);
