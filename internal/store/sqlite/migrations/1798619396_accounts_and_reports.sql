-- Account deletion, data export and reports.

ALTER TABLE users ADD COLUMN deleted_at TIMESTAMP;

-- One row per deleted account: how far the background job is, and later the
-- record that it was done. It has no name or email.
CREATE TABLE erasures (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    user_id INTEGER NOT NULL UNIQUE REFERENCES users,
    by_self BOOLEAN NOT NULL, -- else an admin did it
    total INTEGER NOT NULL, -- messages to delete
    done INTEGER NOT NULL DEFAULT 0,
    error TEXT CHECK (error IN ('storage', 'internal')), -- why the last try stopped
    attempts INTEGER NOT NULL DEFAULT 0,
    next_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL,
    finished_at TIMESTAMP
);

CREATE INDEX erasures_open_idx ON erasures (next_at) WHERE finished_at IS NULL;

-- Files whose row is gone and whose bytes are not yet.
CREATE TABLE erasure_files (
    file_id INTEGER PRIMARY KEY,
    erasure_id INTEGER NOT NULL REFERENCES erasures,
    workspace_id INTEGER NOT NULL,
    storage TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    size INTEGER NOT NULL
);

CREATE INDEX erasure_files_erasure_idx ON erasure_files (erasure_id);

CREATE INDEX files_uploader_idx ON files (uploader_id);

CREATE TABLE exports (
    user_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    state TEXT NOT NULL CHECK (state IN ('preparing', 'ready', 'failed')),
    file TEXT NOT NULL, -- name in DATA_DIR/files/exports
    size INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_at TIMESTAMP NOT NULL,
    requested_at TIMESTAMP NOT NULL,
    expires_at TIMESTAMP -- null while preparing
);

CREATE TABLE reports (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces,
    user_id INTEGER NOT NULL REFERENCES users, -- who it is about
    reporter_id INTEGER REFERENCES users, -- null once their account is deleted
    message_id INTEGER REFERENCES messages, -- null for a report about the person
    reason TEXT NOT NULL CHECK (reason IN ('spam', 'harassment', 'violence_sexual', 'other')),
    note TEXT NOT NULL,
    text TEXT NOT NULL, -- the message when it was reported
    sealed BOOLEAN NOT NULL, -- the text came from the reporter's app: the message is encrypted
    files INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL,
    closed_at TIMESTAMP,
    closed_by INTEGER REFERENCES users
);

CREATE UNIQUE INDEX reports_message_key ON reports (reporter_id, message_id) WHERE message_id IS NOT NULL;

CREATE UNIQUE INDEX reports_user_key ON reports (reporter_id, user_id) WHERE message_id IS NULL AND closed_at IS NULL;

CREATE INDEX reports_user_idx ON reports (user_id);

-- a deleted message's words leave the search index at once, not at a later merge
INSERT INTO messages_fts (messages_fts, rank) VALUES ('secure-delete', 1);
