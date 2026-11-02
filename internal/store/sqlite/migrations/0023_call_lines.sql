-- A line the server writes about a call: {"event","by","seconds","people","missed"}.
-- Its body is '', so it stays out of the search index.
ALTER TABLE messages ADD COLUMN call TEXT;
