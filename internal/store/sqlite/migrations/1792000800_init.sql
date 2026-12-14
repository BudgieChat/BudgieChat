-- Baseline schema of the open server: every table, index and trigger it needs,
-- in one file. Later migrations are named <unix seconds>_<what>.sql and run in
-- name order after this one.

CREATE TABLE workspaces (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    storage_used INTEGER NOT NULL DEFAULT 0, -- sum of file sizes in bytes
    last_rev INTEGER NOT NULL DEFAULT 0, -- the workspace's last changes.rev
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    uid TEXT NOT NULL DEFAULT '',
    relay_secret TEXT NOT NULL DEFAULT '',
    secret TEXT NOT NULL DEFAULT '',
    license TEXT NOT NULL DEFAULT ''
);

CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    email TEXT NOT NULL,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    avatar_file_id INTEGER REFERENCES files ON DELETE SET NULL,
    dnd_until TIMESTAMP,
    deactivated_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    reset_hash BLOB,
    reset_until TIMESTAMP,
    reset_by INTEGER REFERENCES users,
    bot BOOLEAN NOT NULL DEFAULT 0,
    dnd_since TIMESTAMP,
    nick TEXT,
    title TEXT,
    dnd_mode TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX users_email_key ON users (workspace_id, lower(email));

CREATE INDEX users_avatar_file_id_idx ON users (avatar_file_id) WHERE avatar_file_id IS NOT NULL;

CREATE TABLE sessions (
    id INTEGER PRIMARY KEY,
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
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    token_hash BLOB NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    email TEXT, -- only this email can use the invite; needed to bring back a deactivated account
    created_by INTEGER NOT NULL REFERENCES users,
    expires_at TIMESTAMP NOT NULL,
    used_at TIMESTAMP
);

CREATE TABLE settings (
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    key TEXT NOT NULL,
    value TEXT NOT NULL, -- json
    updated_by INTEGER REFERENCES users,
    updated_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (workspace_id, key)
) WITHOUT ROWID;

CREATE TABLE channels (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    kind TEXT NOT NULL CHECK (kind IN ('public', 'private', 'dm')),
    name TEXT,
    dm_key TEXT, -- sorted member ids joined with ':', like 3:8:15
    last_seq INTEGER NOT NULL DEFAULT 0, -- only top level messages get a seq
    created_by INTEGER NOT NULL REFERENCES users,
    archived_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)), encrypted BOOLEAN NOT NULL DEFAULT 0,
    CHECK ((kind = 'dm') = (name IS NULL)),
    CHECK ((kind = 'dm') = (dm_key IS NOT NULL))
);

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
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    channel_id INTEGER NOT NULL REFERENCES channels,
    user_id INTEGER NOT NULL REFERENCES users,
    parent_id INTEGER REFERENCES messages, -- thread root
    seq INTEGER, -- null for thread replies
    client_id BLOB NOT NULL, -- uuid, 16 bytes
    body TEXT NOT NULL, -- raw markdown
    edited_at TIMESTAMP,
    deleted_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)), e2e TEXT, ref_id INTEGER REFERENCES messages ON DELETE SET NULL, call TEXT,
    CHECK ((parent_id IS NULL) = (seq IS NOT NULL))
);

CREATE UNIQUE INDEX messages_channel_seq_key ON messages (channel_id, seq) WHERE parent_id IS NULL;

CREATE INDEX messages_parent_id_idx ON messages (parent_id, id) WHERE parent_id IS NOT NULL;

CREATE UNIQUE INDEX messages_client_id_key ON messages (user_id, client_id);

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
    last_read_id INTEGER NOT NULL DEFAULT 0, unread BOOLEAN NOT NULL DEFAULT 0,
    PRIMARY KEY (root_id, user_id)
) WITHOUT ROWID;

CREATE INDEX thread_follows_user_idx ON thread_follows (user_id, root_id);

CREATE TABLE files (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    uploader_id INTEGER NOT NULL REFERENCES users,
    message_id INTEGER REFERENCES messages, -- null until attached, and for avatars
    kind TEXT NOT NULL CHECK (kind IN ('attachment', 'avatar')),
    state TEXT NOT NULL CHECK (state IN ('uploading', 'ready')),
    name TEXT NOT NULL,
    mime TEXT NOT NULL,
    size INTEGER NOT NULL,
    storage_key TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    storage TEXT NOT NULL DEFAULT 'disk' CHECK (storage IN ('disk', 's3'))
);

CREATE INDEX files_message_id_idx ON files (message_id) WHERE message_id IS NOT NULL;

CREATE INDEX files_unattached_idx ON files (created_at) WHERE message_id IS NULL AND kind = 'attachment';

CREATE INDEX files_uploading_idx ON files (created_at) WHERE state = 'uploading';

CREATE TABLE changes (
    workspace_id INTEGER NOT NULL,
    rev INTEGER NOT NULL,
    channel_id INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    PRIMARY KEY (workspace_id, rev)
);

CREATE TABLE notify_jobs (
    user_id INTEGER NOT NULL,
    channel_id INTEGER NOT NULL,
    root_id INTEGER NOT NULL DEFAULT 0,
    last_message_id INTEGER NOT NULL,
    msg_count INTEGER NOT NULL DEFAULT 1,
    run_at TIMESTAMP NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'pushed')),
    pushed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)), urgent BOOLEAN NOT NULL DEFAULT 0, held BOOLEAN NOT NULL DEFAULT 0, -- start of this round, for notify.job_ttl_h
    PRIMARY KEY (user_id, channel_id, root_id)
) WITHOUT ROWID;

CREATE INDEX notify_jobs_run_at_idx ON notify_jobs (run_at) WHERE state = 'pending';

CREATE INDEX thread_follows_unread_idx ON thread_follows (user_id, root_id) WHERE unread = 1;

CREATE VIRTUAL TABLE messages_fts USING fts5(body, content = 'messages', content_rowid = 'id', prefix = '2 3 4 5 6 7 8', detail = none);
-- automerge 4: inserts merge the search index themselves
INSERT INTO messages_fts (messages_fts, rank) VALUES ('automerge', 4);

CREATE INDEX changes_message_rev_idx ON changes (message_id, rev);

CREATE INDEX notify_jobs_last_message_idx ON notify_jobs (last_message_id);

CREATE UNIQUE INDEX channels_name_key ON channels (workspace_id, lower(name)) WHERE kind = 'public';

CREATE INDEX changes_channel_rev_idx ON changes (channel_id, rev);

CREATE TABLE user_keys (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    box TEXT NOT NULL,
    sign TEXT NOT NULL,
    locked TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    recovery_locked TEXT
);

CREATE INDEX user_keys_user_idx ON user_keys (user_id, id);

CREATE TABLE reminders (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    message_id INTEGER NOT NULL REFERENCES messages ON DELETE CASCADE,
    remind_at TIMESTAMP NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'done')),
    sent_at TIMESTAMP,
    done_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);

CREATE INDEX reminders_due_idx ON reminders (remind_at) WHERE state = 'pending';

CREATE INDEX reminders_user_idx ON reminders (user_id, state, remind_at);

CREATE UNIQUE INDEX users_nick_key ON users (workspace_id, lower(nick)) WHERE nick IS NOT NULL;

CREATE UNIQUE INDEX users_bot_key ON users (workspace_id) WHERE bot AND email = '';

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

CREATE TABLE pinned_messages (
    message_id INTEGER PRIMARY KEY REFERENCES messages ON DELETE CASCADE,
    channel_id INTEGER NOT NULL REFERENCES channels ON DELETE CASCADE,
    pinned_by INTEGER NOT NULL REFERENCES users,
    pinned_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);

CREATE INDEX pinned_messages_channel_idx ON pinned_messages (channel_id, pinned_at);
