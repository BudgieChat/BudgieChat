-- the server no longer renders markdown, so its cache setting is gone
DELETE FROM settings WHERE key = 'render.cache_mb';
