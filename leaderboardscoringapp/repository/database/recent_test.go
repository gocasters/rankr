package postgrerepository

import (
	"os"
	"testing"

	"github.com/gocasters/rankr/pkg/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestRecentScores(t *testing.T) {
	dsn := os.Getenv("RANKR_TEST_POSTGRES")
	if testing.Short() || dsn == "" {
		t.Skip("set RANKR_TEST_POSTGRES and run without -short")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	defer pool.Close()
	_, err = pool.Exec(ctx, `
CREATE TEMP TABLE processed_score_events(id bigserial, repo_id bigint, event_type text, score_delta bigint, event_timestamp timestamp, source_event_id text);
CREATE TEMP TABLE score_event_voids(source_event_id text);
INSERT INTO processed_score_events(repo_id,event_type,score_delta,event_timestamp,source_event_id)
SELECT 5001,'issue_opened',i,'2026-11-21',i::text FROM generate_series(1,12) i;
INSERT INTO processed_score_events(repo_id,event_type,score_delta,event_timestamp,source_event_id) VALUES
(5002,'issue_opened',42,'2026-11-24','other'),(5001,'issue_closed',41,'2026-11-23','void'),
(5001,'issue_closed',40,'2026-11-22','latest'),(5001,'issue_closed',39,'2026-11-20','older');
INSERT INTO score_event_voids VALUES ('void');`)
	require.NoError(t, err)
	repo := NewPostgresSQLRepository(&database.Database{Pool: pool}, RetryConfig{})
	events, err := repo.RecentScores(ctx, 5001)
	require.NoError(t, err)
	require.Len(t, events, 10)
	require.Equal(t, int64(40), events[0].Score)
	require.Equal(t, int64(12), events[1].Score)
	require.Equal(t, int64(4), events[9].Score)
	empty, err := repo.RecentScores(ctx, 5003)
	require.NoError(t, err)
	require.Empty(t, empty)
}
