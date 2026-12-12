-- +migrate Up
ALTER TABLE contributors ADD COLUMN last_github_update timestamptz;
ALTER TABLE contributors ADD COLUMN github_display_name text;
ALTER TABLE contributors ADD COLUMN github_avatar_url text;

-- +migrate Down
ALTER TABLE contributors DROP COLUMN IF EXISTS github_avatar_url;
ALTER TABLE contributors DROP COLUMN IF EXISTS github_display_name;
ALTER TABLE contributors DROP COLUMN IF EXISTS last_github_update;
