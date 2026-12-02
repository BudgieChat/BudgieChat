-- dnd_mode is the do not disturb mode: '' for plain dnd, the rest come from
-- the Pro module. dnd_focus was its only mode so far.
ALTER TABLE users ADD COLUMN dnd_mode TEXT NOT NULL DEFAULT '';
UPDATE users SET dnd_mode = 'focus' WHERE dnd_focus;
ALTER TABLE users DROP COLUMN dnd_focus;
