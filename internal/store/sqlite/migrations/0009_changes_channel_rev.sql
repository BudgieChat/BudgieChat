-- sync reads the log per channel of the user, not the whole workspace
CREATE INDEX changes_channel_rev_idx ON changes (channel_id, rev);
