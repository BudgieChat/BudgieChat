-- First schema. Ids never come back after a delete (AUTOINCREMENT); JSON sends them as strings.
-- Times are unix milliseconds in TIMESTAMP columns, so the driver reads them as time.Time.
-- users and channels are never hard deleted by the app.

CREATE TABLE workspaces (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    storage_used INTEGER NOT NULL DEFAULT 0, -- sum of file sizes in bytes
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);

CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    email TEXT NOT NULL,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    avatar_file_id INTEGER REFERENCES files ON DELETE SET NULL,
    dnd_until TIMESTAMP,
    deactivated_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
-- lower() folds ASCII only
CREATE UNIQUE INDEX users_email_key ON users (workspace_id, lower(email));
CREATE INDEX users_avatar_file_id_idx ON users (avatar_file_id) WHERE avatar_file_id IS NOT NULL;

CREATE TABLE sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    token_hash BLOB NOT NULL UNIQUE, -- sha-256 of the token
    platform TEXT NOT NULL CHECK (platform IN ('macos', 'ios', 'android', 'web')),
    device_name TEXT NOT NULL DEFAULT '',
    push_token TEXT,
    last_seen_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE UNIQUE INDEX sessions_push_token_key ON sessions (user_id, push_token) WHERE push_token IS NOT NULL;

CREATE TABLE invites (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    token_hash BLOB NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    email TEXT, -- only this email can use the invite; needed to bring back a deactivated account
    created_by INTEGER NOT NULL REFERENCES users,
    expires_at TIMESTAMP NOT NULL,
    used_at TIMESTAMP
);

-- only values that differ from the defaults in code
CREATE TABLE settings (
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    key TEXT NOT NULL,
    value TEXT NOT NULL, -- json
    updated_by INTEGER REFERENCES users,
    updated_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (workspace_id, key)
) WITHOUT ROWID;

CREATE TABLE channels (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    kind TEXT NOT NULL CHECK (kind IN ('public', 'private', 'dm')),
    name TEXT,
    dm_key TEXT, -- sorted member ids joined with ':', like 3:8:15
    last_seq INTEGER NOT NULL DEFAULT 0, -- only top level messages get a seq
    created_by INTEGER NOT NULL REFERENCES users,
    archived_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    CHECK ((kind = 'dm') = (name IS NULL)),
    CHECK ((kind = 'dm') = (dm_key IS NOT NULL))
);
CREATE UNIQUE INDEX channels_name_key ON channels (workspace_id, lower(name)) WHERE kind <> 'dm';
CREATE UNIQUE INDEX channels_dm_key_key ON channels (workspace_id, dm_key) WHERE dm_key IS NOT NULL;

CREATE TABLE channel_members (
    channel_id INTEGER NOT NULL REFERENCES channels,
    user_id INTEGER NOT NULL REFERENCES users,
    last_read_seq INTEGER NOT NULL DEFAULT 0,
    notify_level TEXT NOT NULL CHECK (notify_level IN ('all', 'mentions', 'none')),
    muted BOOLEAN NOT NULL DEFAULT 0,
    joined_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (channel_id, user_id)
) WITHOUT ROWID;
CREATE INDEX channel_members_user_id_idx ON channel_members (user_id);

CREATE TABLE messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    channel_id INTEGER NOT NULL REFERENCES channels,
    user_id INTEGER NOT NULL REFERENCES users,
    parent_id INTEGER REFERENCES messages, -- thread root
    seq INTEGER, -- null for thread replies
    client_id BLOB NOT NULL, -- uuid, 16 bytes
    body TEXT NOT NULL, -- raw markdown
    edited_at TIMESTAMP,
    deleted_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    CHECK ((parent_id IS NULL) = (seq IS NOT NULL))
);
-- queries must write "parent_id IS NULL" to use the partial indexes
CREATE UNIQUE INDEX messages_channel_seq_key ON messages (channel_id, seq) WHERE parent_id IS NULL;
CREATE INDEX messages_parent_id_idx ON messages (parent_id, id) WHERE parent_id IS NOT NULL;
CREATE UNIQUE INDEX messages_client_id_key ON messages (user_id, client_id);

-- search index over body. prefix: 2 to 4 letter prefixes are read from their
-- own index; without it a prefix of a common word merges huge lists in memory
-- (seconds on 10M messages, and an out of memory panic under ncruces' 32 MB
-- limit on 32-bit). detail=none keeps rowids only: no phrase search, and the
-- index is smaller.
CREATE VIRTUAL TABLE messages_fts USING fts5(body, content = 'messages', content_rowid = 'id', prefix = '2 3 4', detail = none);
CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts (rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER messages_fts_update AFTER UPDATE OF body ON messages BEGIN
    INSERT INTO messages_fts (messages_fts, rowid, body) VALUES ('delete', old.id, old.body);
    INSERT INTO messages_fts (rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages BEGIN
    INSERT INTO messages_fts (messages_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;

CREATE TABLE threads (
    root_id INTEGER PRIMARY KEY REFERENCES messages,
    channel_id INTEGER NOT NULL REFERENCES channels,
    reply_count INTEGER NOT NULL DEFAULT 0,
    last_reply_id INTEGER NOT NULL,
    last_reply_at TIMESTAMP NOT NULL
);
-- thread_unread in the channel list reads one channel's recent threads
CREATE INDEX threads_channel_last_reply_idx ON threads (channel_id, last_reply_at);

-- channel_id, seq and root_id are copied from the message,
-- so unread mention counts do not join messages
CREATE TABLE mentions (
    message_id INTEGER NOT NULL REFERENCES messages,
    user_id INTEGER NOT NULL REFERENCES users,
    channel_id INTEGER NOT NULL,
    seq INTEGER,
    root_id INTEGER,
    PRIMARY KEY (message_id, user_id),
    CHECK ((seq IS NULL) <> (root_id IS NULL))
) WITHOUT ROWID;
CREATE INDEX mentions_channel_idx ON mentions (user_id, channel_id, seq) WHERE seq IS NOT NULL;
CREATE INDEX mentions_thread_channel_idx ON mentions (user_id, channel_id, root_id, message_id) WHERE root_id IS NOT NULL;

CREATE TABLE reactions (
    message_id INTEGER NOT NULL REFERENCES messages,
    user_id INTEGER NOT NULL REFERENCES users,
    emoji TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (message_id, user_id, emoji)
) WITHOUT ROWID;

CREATE TABLE thread_follows (
    root_id INTEGER NOT NULL REFERENCES messages,
    user_id INTEGER NOT NULL REFERENCES users,
    last_read_id INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (root_id, user_id)
) WITHOUT ROWID;
CREATE INDEX thread_follows_user_idx ON thread_follows (user_id, root_id);

CREATE TABLE files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    uploader_id INTEGER NOT NULL REFERENCES users,
    message_id INTEGER REFERENCES messages, -- null until attached, and for avatars
    kind TEXT NOT NULL CHECK (kind IN ('attachment', 'avatar')),
    state TEXT NOT NULL CHECK (state IN ('uploading', 'ready')),
    name TEXT NOT NULL,
    mime TEXT NOT NULL,
    size INTEGER NOT NULL,
    storage_key TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX files_message_id_idx ON files (message_id) WHERE message_id IS NOT NULL;
CREATE INDEX files_unattached_idx ON files (created_at) WHERE message_id IS NULL AND kind = 'attachment';
CREATE INDEX files_uploading_idx ON files (created_at) WHERE state = 'uploading';

-- insert only sync log, no fks. One writer at a time, so rev order is commit order.
CREATE TABLE changes (
    rev INTEGER PRIMARY KEY AUTOINCREMENT, -- never reused, even when old rows are pruned
    workspace_id INTEGER NOT NULL,
    channel_id INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX changes_workspace_rev_idx ON changes (workspace_id, rev);

-- open jobs only, a closed job is deleted. root_id 0 means channel level.
CREATE TABLE notify_jobs (
    user_id INTEGER NOT NULL,
    channel_id INTEGER NOT NULL,
    root_id INTEGER NOT NULL DEFAULT 0,
    last_message_id INTEGER NOT NULL,
    msg_count INTEGER NOT NULL DEFAULT 1,
    run_at TIMESTAMP NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'pushed')),
    pushed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)), -- start of this round, for notify.job_ttl_h
    PRIMARY KEY (user_id, channel_id, root_id)
) WITHOUT ROWID;
CREATE INDEX notify_jobs_run_at_idx ON notify_jobs (run_at) WHERE state = 'pending';
