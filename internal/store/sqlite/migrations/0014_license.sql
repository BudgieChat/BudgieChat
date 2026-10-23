-- the license file an admin uploaded; checked again at every start
ALTER TABLE workspaces ADD COLUMN license TEXT NOT NULL DEFAULT '';
