package postgrerepository

import (
	"context"
	"errors"
	"fmt"
	"github.com/gocasters/rankr/pkg/logger"
	"github.com/gocasters/rankr/pkg/statuscode"
	"log/slog"
	"math/rand" //nolint:depguard // retry jitter only, not security-sensitive; TODO(#285 follow-up): switch to crypto/rand or an injected source
	"time"

	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type RetryConfig struct {
	MaxRetries int           `koanf:"max_retries"`
	RetryDelay time.Duration `koanf:"retry_delay"`
}

// PostgreSQLRepository handles persistence of processed events and snapshots
type PostgreSQLRepository struct {
	postgreSQL  *database.Database
	retryConfig RetryConfig
}

func NewPostgresSQLRepository(db *database.Database, config RetryConfig) leaderboardscoring.EventPersistence {
	return &PostgreSQLRepository{
		postgreSQL:  db,
		retryConfig: config,
	}
}

func (db PostgreSQLRepository) RecentScores(ctx context.Context, repoID int64) ([]leaderboardscoring.RecentScore, error) {
	const query = `
		SELECT event_type, score_delta, event_timestamp
		FROM processed_score_events e
		WHERE repo_id = $1
		  AND NOT EXISTS (SELECT 1 FROM score_event_voids v WHERE v.source_event_id = e.source_event_id)
		ORDER BY event_timestamp DESC, id DESC
		LIMIT 10`
	rows, err := db.postgreSQL.Pool.Query(ctx, query, repoID)
	if err != nil {
		return nil, fmt.Errorf("query recent scores: %w", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[leaderboardscoring.RecentScore])
	if err != nil {
		return nil, fmt.Errorf("read recent scores: %w", err)
	}
	return events, nil
}

func (db PostgreSQLRepository) AddProcessedScoreEvents(ctx context.Context, events []leaderboardscoring.ProcessedScoreEvent) error {
	if len(events) == 0 {
		return nil
	}

	return db.retryOperation(
		ctx,
		func() error {
			return db.insertBatchProcessedScoreEvent(ctx, events)
		},
	)
}

func (db PostgreSQLRepository) AddSnapshot(ctx context.Context, snapshots []leaderboardscoring.SnapshotRow) error {
	if len(snapshots) == 0 {
		return nil
	}

	return db.retryOperation(ctx, func() error {
		return db.insertBatchSnapshot(ctx, snapshots)
	})
}

// retryOperation - Generic retry logic
func (db PostgreSQLRepository) retryOperation(ctx context.Context, operation func() error) error {
	var lastErr error
	var defaultDelay = 100 * time.Millisecond

	// Ensure at least one attempt
	maxRetries := db.retryConfig.MaxRetries
	if maxRetries < 1 {
		maxRetries = 1
	}

	base := db.retryConfig.RetryDelay
	if base <= 0 {
		base = defaultDelay
	}

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			// Exponential backoff: base, 2×base, 4×base, ...
			exp := base << (attempt - 2)

			// Jitter (random between 0 and exp
			jitter := time.Duration(rand.Int63n(int64(exp)))

			delay := exp + jitter

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}

		err := operation()
		if err == nil {
			return nil // Success
		}

		lastErr = err

		if !isRetryableError(err) {
			return fmt.Errorf("non-retryable error: %w", err)
		}
	}

	return fmt.Errorf("failed after %d attempts: %w", maxRetries, lastErr)
}
func (db PostgreSQLRepository) insertBatchProcessedScoreEvent(ctx context.Context, events []leaderboardscoring.ProcessedScoreEvent) error {
	tx, err := db.postgreSQL.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		CREATE TEMP TABLE incoming_score_events (
			position BIGINT NOT NULL,
			user_id VARCHAR(100) NOT NULL,
			event_type VARCHAR(50) NOT NULL,
			event_timestamp TIMESTAMP NOT NULL,
			score_delta BIGINT NOT NULL,
			source_event_id VARCHAR(255),
			repo_id BIGINT,
			redis_keys TEXT[]
		) ON COMMIT DROP
	`)
	if err != nil {
		return fmt.Errorf("create temp table: %w", err)
	}

	columns := []string{
		"position",
		"user_id",
		"event_type",
		"event_timestamp",
		"score_delta",
		"source_event_id",
		"repo_id",
		"redis_keys",
	}

	rows := make([][]interface{}, len(events))
	for i, event := range events {
		rows[i] = []interface{}{
			int64(i),
			event.UserID,
			event.EventName.String(),
			event.Timestamp,
			event.Score,
			event.SourceEventID,
			event.RepoID,
			event.RedisKeys,
		}
	}

	_, err = tx.CopyFrom(
		ctx,
		pgx.Identifier{"incoming_score_events"},
		columns,
		pgx.CopyFromRows(rows),
	)
	if err != nil {
		return fmt.Errorf("copy from: %w", err)
	}

	// A retried event can be published twice; keep one row per source event and user.
	_, err = tx.Exec(ctx, `
		INSERT INTO processed_score_events
			(user_id, event_type, event_timestamp, score_delta, source_event_id, repo_id, redis_keys)
		SELECT user_id, event_type, event_timestamp, score_delta, source_event_id, repo_id, redis_keys
		FROM incoming_score_events AS incoming
		WHERE source_event_id = ''
			OR (
				NOT EXISTS (
					SELECT 1 FROM processed_score_events AS stored
					WHERE stored.source_event_id = incoming.source_event_id
						AND stored.user_id = incoming.user_id
				)
				AND NOT EXISTS (
					SELECT 1 FROM incoming_score_events AS earlier
					WHERE earlier.source_event_id = incoming.source_event_id
						AND earlier.user_id = incoming.user_id
						AND earlier.position < incoming.position
				)
			)
		ORDER BY position
	`)
	if err != nil {
		return fmt.Errorf("insert processed score events: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

// insertBatchSnapshot inserts multiple user score snapshots using a three-step process
// to ensure idempotency and optimal performance.
//
// Returns:
//   - nil on success (including when all snapshots were duplicates)
//   - error if database operation fails (connection, syntax, constraint violations other than duplicates)
func (db PostgreSQLRepository) insertBatchSnapshot(ctx context.Context, snapshots []leaderboardscoring.SnapshotRow) error {
	if len(snapshots) == 0 {
		return nil
	}

	tx, err := db.postgreSQL.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Step 1: Create temp table
	_, err = tx.Exec(ctx, `
        CREATE TEMP TABLE temp_snapshot (
            rank BIGINT NOT NULL,
            user_id VARCHAR(100) NOT NULL,
            total_score BIGINT NOT NULL,
			leaderboard_key VARCHAR(250) NOT NULL,
            snapshot_timestamp TIMESTAMP NOT NULL
        ) ON COMMIT DROP
    `)
	if err != nil {
		return fmt.Errorf("create temp table: %w", err)
	}

	// Step 2: Bulk insert to temp table using CopyFrom
	columns := []string{"rank", "user_id", "total_score", "leaderboard_key", "snapshot_timestamp"}
	rows := make([][]interface{}, len(snapshots))
	for i, ss := range snapshots {
		rows[i] = []interface{}{
			ss.Rank,
			ss.UserID,
			ss.TotalScore,
			ss.LeaderboardKey,
			ss.SnapshotTimestamp,
		}
	}

	_, err = tx.CopyFrom(
		ctx,
		pgx.Identifier{"temp_snapshot"},
		columns,
		pgx.CopyFromRows(rows),
	)
	if err != nil {
		return fmt.Errorf("copy to temp table: %w", err)
	}

	// Step 3: Insert only new snapshots (ignore duplicates)
	_, err = tx.Exec(ctx, `
        INSERT INTO snapshot (rank, user_id, total_score, leaderboard_key, snapshot_timestamp)
        SELECT rank, user_id, total_score, leaderboard_key, snapshot_timestamp
        FROM temp_snapshot
        ON CONFLICT (user_id, leaderboard_key, snapshot_timestamp) DO NOTHING
    `)
	if err != nil {
		return fmt.Errorf("insert snapshots: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

// isRetryableError determines if an error should trigger a retry
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case statuscode.ErrCodeUniqueViolation:
			return false
		case statuscode.ErrCodeForeignKeyViolation:
			return false

		case statuscode.ErrCodeSerializationFailure,
			statuscode.ErrCodeDeadlockDetected:
			return true

		case statuscode.ErrCodeConnectionException,
			statuscode.ErrCodeConnectionNotExist,
			statuscode.ErrCodeConnectionFailure:
			logger.L().Info("postgres connection error; will retry",
				slog.String("code", pgErr.Code),
				slog.String("severity", pgErr.Severity),
				slog.String("message", pgErr.Message),
			)
			return true

		case statuscode.ErrTooManyConnections:
			return true
		}
	}

	return false
}
func (db PostgreSQLRepository) GetVCSUserScoreBreakdown(ctx context.Context, userID string) (leaderboardscoring.ScoreBreakdown, error) {
	query := `
		SELECT
			COALESCE(SUM(
				CASE
					WHEN event_type IN ('pull_request_opened', 'pull_request_closed')
					THEN score_delta
					ELSE 0
				END
			), 0) AS score_pr,
			COALESCE(SUM(
				CASE
					WHEN event_type IN ('issue_opened', 'issue_closed', 'issue_comment')
					THEN score_delta
					ELSE 0
				END
			), 0) AS score_issue,
			COALESCE(SUM(
				CASE
					WHEN event_type = 'pull_request_review'
					THEN score_delta
					ELSE 0
				END
			), 0) AS score_review
		FROM processed_score_events
		WHERE user_id = $1
		  AND NOT EXISTS (
				SELECT 1
				FROM score_event_voids
				WHERE score_event_voids.source_event_id = processed_score_events.source_event_id
		  );
	`

	var scoreBreakdown leaderboardscoring.ScoreBreakdown

	err := db.postgreSQL.Pool.QueryRow(ctx, query, userID).Scan(
		&scoreBreakdown.PR,
		&scoreBreakdown.Issue,
		&scoreBreakdown.Review,
	)
	if err != nil {
		return leaderboardscoring.ScoreBreakdown{}, err
	}

	return scoreBreakdown, nil
}

func (db PostgreSQLRepository) ListProcessedScoreEventsBySourceEventId(ctx context.Context, sourceEventID string) ([]leaderboardscoring.ProcessedScoreEvent, error) {
	query := `
				SELECT
    					id,
    					user_id,
    					source_event_id,
    					repo_id,
    					event_type,
    					event_timestamp,
    					score_delta,
    					redis_keys
				FROM processed_score_events
				WHERE source_event_id = $1;
`

	rows, err := db.postgreSQL.Pool.Query(ctx, query, sourceEventID)
	if err != nil {
		return nil, fmt.Errorf("list processed score events: %w", err)
	}

	defer rows.Close()
	events := make([]leaderboardscoring.ProcessedScoreEvent, 0)
	for rows.Next() {
		var event leaderboardscoring.ProcessedScoreEvent
		err := rows.Scan(
			&event.ID,
			&event.UserID,
			&event.SourceEventID,
			&event.RepoID,
			&event.EventName,
			&event.Timestamp,
			&event.Score,
			&event.RedisKeys,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan processed score event: %w", err)
		}

		events = append(events, event)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate processed score events: %w", err)
	}

	return events, nil
}

func (db PostgreSQLRepository) IsVoided(ctx context.Context, sourceEventID string) (bool, error) {
	query := `
			SELECT EXISTS(
			    SELECT 1
			    FROM score_event_voids
			    WHERE source_event_id = $1
			);
`
	var exists bool
	if err := db.postgreSQL.Pool.QueryRow(ctx, query, sourceEventID).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to find score event void: %w", err)
	}

	return exists, nil
}

func (db PostgreSQLRepository) CreateScoreEventVoid(ctx context.Context, void leaderboardscoring.ScoreEventVoid) error {
	query := `
		INSERT INTO score_event_voids (
			source_event_id,
			actor_id,
			reason
		)
		VALUES ($1, $2, $3);
	`

	_, err := db.postgreSQL.Pool.Exec(ctx, query, void.SourceEventID, void.ActorID, void.Reason)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return leaderboardscoring.ErrScoreEventAlreadyVoided
		}

		return fmt.Errorf("failed create score event void: %w", err)
	}

	return nil
}

func (db PostgreSQLRepository) UpdateRedisSyncedScoreEventVoid(ctx context.Context, sourceEventID string) error {
	query := `
			UPDATE score_event_voids
			SET redis_synced = TRUE
			WHERE source_event_id = $1;
`

	err := db.retryOperation(ctx, func() error {
		result, err := db.postgreSQL.Pool.Exec(ctx, query, sourceEventID)
		if err != nil {
			return err
		}

		if result.RowsAffected() == 0 {
			return fmt.Errorf("score event void not found: %q", sourceEventID)
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("update redis sync status: %w", err)
	}

	return nil
}

func (db PostgreSQLRepository) GetScoreEventVoid(ctx context.Context, sourceEventID string) (leaderboardscoring.ScoreEventVoid, error) {
	query := `
		SELECT
			source_event_id,
			actor_id,
			reason,
			redis_synced
		FROM score_event_voids
		WHERE source_event_id = $1;
	`

	var eventVoid leaderboardscoring.ScoreEventVoid

	err := db.postgreSQL.Pool.QueryRow(ctx, query, sourceEventID).Scan(
		&eventVoid.SourceEventID,
		&eventVoid.ActorID,
		&eventVoid.Reason,
		&eventVoid.RedisSynced,
	)
	if err != nil {
		return leaderboardscoring.ScoreEventVoid{}, fmt.Errorf(
			"get score event void: %w",
			err,
		)
	}

	return eventVoid, nil
}

func (db PostgreSQLRepository) ListPendingScoreEventVoids(ctx context.Context) ([]leaderboardscoring.ScoreEventVoid, error) {
	query := `
		SELECT
			source_event_id,
			actor_id,
			reason,
			redis_synced
		FROM score_event_voids
		WHERE redis_synced = FALSE;
	`

	rows, err := db.postgreSQL.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list pending score event voids: %w", err)
	}
	defer rows.Close()

	voids := make([]leaderboardscoring.ScoreEventVoid, 0)

	for rows.Next() {
		var eventVoid leaderboardscoring.ScoreEventVoid

		if err := rows.Scan(
			&eventVoid.SourceEventID,
			&eventVoid.ActorID,
			&eventVoid.Reason,
			&eventVoid.RedisSynced,
		); err != nil {
			return nil, fmt.Errorf("scan score event void: %w", err)
		}

		voids = append(voids, eventVoid)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate score event voids: %w", err)
	}

	return voids, nil
}
