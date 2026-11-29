-- +migrate Up
ALTER TABLE contributors ADD COLUMN last_github_update timestamptz;
ALTER TABLE contributors ADD COLUMN github_display_name text;
ALTER TABLE contributors ADD COLUMN github_avatar_url text;
