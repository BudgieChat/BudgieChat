-- incoming webhooks. Each one posts into one channel as its own bot user, so
-- its messages keep the name after the webhook is deleted. Budgie, the reminder
-- bot, is the bot with the empty email; a webhook's user gets 'webhook:<hex>',
-- which no real account can have.
DROP INDEX users_bot_key;
CREATE UNIQUE INDEX users_bot_key ON users (workspace_id) WHERE bot AND email = '';

-- the token in the url is stored only as its sha-256. secret checks the
-- signature of github, gitlab and sentry requests; null: not checked. It stays
-- in plain text: the hmac needs it.
CREATE TABLE webhooks (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    channel_id INTEGER NOT NULL REFERENCES channels,
    user_id INTEGER NOT NULL REFERENCES users,
    token_hash BLOB NOT NULL UNIQUE,
    secret TEXT,
    created_by INTEGER NOT NULL REFERENCES users,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX webhooks_workspace_idx ON webhooks (workspace_id);
