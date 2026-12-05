-- +migrate Up
ALTER TABLE processed_score_events
    ADD COLUMN source_event_id VARCHAR(100),
    ADD COLUMN repo_id BIGINT,
    ADD COLUMN redis_keys TEXT[];

CREATE INDEX idx_score_events_source_event_id ON processed_score_events (source_event_id);

-- +migrate Down
DROP INDEX IF EXISTS idx_score_events_source_event_id;

ALTER TABLE processed_score_events
    DROP COLUMN IF EXISTS source_event_id,
    DROP COLUMN IF EXISTS repo_id,
    DROP COLUMN IF EXISTS redis_keys;