-- budgie: one bot user per workspace. It posts reminders into a dm only it can write in.
ALTER TABLE users ADD COLUMN bot BOOLEAN NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX users_bot_key ON users (workspace_id) WHERE bot;
-- a budgie message points at the message it reminds about
ALTER TABLE messages ADD COLUMN ref_id INTEGER REFERENCES messages ON DELETE SET NULL;

-- one-shot reminders a user sets for themselves. pending until remind_at,
-- sent once budgie posted it, done when the user says so.
CREATE TABLE reminders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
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
