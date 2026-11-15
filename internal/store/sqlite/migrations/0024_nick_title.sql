-- nick: a user's handle for mentions, unique in the workspace in any case.
-- null for the bot and for people from before nicks; nulls never clash.
-- title: what the user does, shown on their card. null: none.
ALTER TABLE users ADD COLUMN nick TEXT;
ALTER TABLE users ADD COLUMN title TEXT;
CREATE UNIQUE INDEX users_nick_key ON users (workspace_id, lower(nick)) WHERE nick IS NOT NULL;
