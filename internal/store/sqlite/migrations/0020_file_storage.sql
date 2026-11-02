-- where the bytes of a file are: the server's disk or the workspace's s3 bucket.
-- storage_key is the path inside it; ready files on disk already have theirs.
ALTER TABLE files ADD COLUMN storage TEXT NOT NULL DEFAULT 'disk' CHECK (storage IN ('disk', 's3'));
-- uploads still running get the same disk key file.Key makes
UPDATE files SET storage_key = printf('%02x/%02x/%d', id & 255, (id >> 8) & 255, id) WHERE storage_key = '';
