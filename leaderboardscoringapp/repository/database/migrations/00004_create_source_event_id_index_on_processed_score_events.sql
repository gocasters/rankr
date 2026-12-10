-- +migrate Up notransaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_score_events_source_event_id
    ON processed_score_events (source_event_id);

-- +migrate Down notransaction
DROP INDEX CONCURRENTLY IF EXISTS idx_score_events_source_event_id;
