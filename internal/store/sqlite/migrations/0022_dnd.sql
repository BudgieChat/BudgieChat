-- do not disturb: dnd_since is when it began (null: off), dnd_until when it
-- ends (null: until the user turns it off), dnd_focus the Pro focus cycle.
ALTER TABLE users ADD COLUMN dnd_since TIMESTAMP;
ALTER TABLE users ADD COLUMN dnd_focus BOOLEAN NOT NULL DEFAULT 0;
UPDATE users SET dnd_since = CAST(unixepoch('subsec') * 1000 AS INTEGER)
    WHERE dnd_until > CAST(unixepoch('subsec') * 1000 AS INTEGER);
UPDATE users SET dnd_until = NULL WHERE dnd_since IS NULL;

-- urgent: a "notify anyway" dm is in the job, it goes through dnd.
-- held: focus mode keeps the job for the digest at the next break.
ALTER TABLE notify_jobs ADD COLUMN urgent BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE notify_jobs ADD COLUMN held BOOLEAN NOT NULL DEFAULT 0;
