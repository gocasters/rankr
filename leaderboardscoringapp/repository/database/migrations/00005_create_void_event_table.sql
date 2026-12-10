-- +migrate Up
CREATE TABLE score_event_voids(
    id              BIGSERIAL PRIMARY KEY,
    source_event_id VARCHAR(255) NOT NULL UNIQUE,
    actor_id        BIGINT NOT NULL,
    reason          VARCHAR(511) NOT NULL,
    redis_synced    BOOLEAN NOT NULL DEFAULT false,
    created_at      TIMESTAMP NOT NULL DEFAULT NOW()
);

-- +migrate Down
DROP TABLE IF EXISTS score_event_voids;