-- changes (message_id, rev): sync asks per change if the message changed again
-- later. notify_jobs (last_message_id): deleting a message finds its jobs.
CREATE INDEX changes_message_rev_idx ON changes (message_id, rev);
CREATE INDEX notify_jobs_last_message_idx ON notify_jobs (last_message_id);
