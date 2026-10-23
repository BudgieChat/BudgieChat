-- Members other than the requester do not end a request for everyone: each
-- one who gave keys back or turned it down only hides it from themselves. The
-- ids of those members, a json array; once it has every other member, the
-- request closes.
ALTER TABLE key_requests ADD COLUMN dismissed TEXT NOT NULL DEFAULT '[]';
