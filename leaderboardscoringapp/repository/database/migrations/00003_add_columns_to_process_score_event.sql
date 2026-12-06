-- +migrate Up
ALTER TABLE processed_score_events
    ADD COLUMN source_event_id VARCHAR(255),
    ADD COLUMN repo_id BIGINT,
    ADD COLUMN redis_keys TEXT[];


-- +migrate Down
ALTER TABLE processed_score_events
    DROP COLUMN IF EXISTS source_event_id,
    DROP COLUMN IF EXISTS repo_id,
    DROP COLUMN IF EXISTS redis_keys;