-- pushes carry only ids now, so the push text setting is gone
DELETE FROM settings WHERE key = 'push.content';
