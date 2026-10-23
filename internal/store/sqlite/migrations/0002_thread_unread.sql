-- thread_follows.unread: the thread has replies this follower has not read.
-- The channel list counts only these rows, so its cost follows the unread
-- threads, not every thread in the channel or every follow ever made.
ALTER TABLE thread_follows ADD COLUMN unread BOOLEAN NOT NULL DEFAULT 0;
UPDATE thread_follows SET unread = 1
    WHERE last_read_id < (SELECT last_reply_id FROM threads t WHERE t.root_id = thread_follows.root_id);
CREATE INDEX thread_follows_unread_idx ON thread_follows (user_id, root_id) WHERE unread = 1;

-- nothing reads threads by channel any more
DROP INDEX threads_channel_last_reply_idx;
