-- Names are unique among public channels only: a private channel's name must
-- not show to others or block the name. channels.Create keeps a private channel
-- from taking a public name.
DROP INDEX channels_name_key;
CREATE UNIQUE INDEX channels_name_key ON channels (workspace_id, lower(name)) WHERE kind = 'public';
