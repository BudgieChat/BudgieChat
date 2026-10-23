-- who made a reset link; null for the server's shell (chat reset-link). Like an
-- invite, a link works only while that admin is still an active admin.
ALTER TABLE users ADD COLUMN reset_by INTEGER REFERENCES users;
