package redisrepository

import (
	"context"
	"fmt"
	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/logger"
	"github.com/gocasters/rankr/pkg/timettl"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"time"
)

// RedisLeaderboardRepository manages leaderboard using Redis Sorted Sets (ZSET)
type RedisLeaderboardRepository struct {
	client *redis.Client
}

func NewRedisLeaderboardRepository(client *redis.Client) leaderboardscoring.LeaderboardCache {
	return &RedisLeaderboardRepository{
		client: client,
	}
}

func (r *RedisLeaderboardRepository) UpsertScores(ctx context.Context, score *leaderboardscoring.UpsertScore, timeframe leaderboardscoring.Timeframe) error {
	log := logger.L()

	if score == nil {
		log.Debug("nil UpsertScore; skipping upsert")
		return nil
	}

	if len(score.Keys) == 0 || score.UserID == "" {
		log.Debug("invalid UpsertScore; skipping",
			slog.Int("keys_len", len(score.Keys)),
			slog.String("user_id", score.UserID))
		return nil
	}

	var expiresAt int64
	if timeframe != leaderboardscoring.AllTime {
		endOfPeriod, err := timettl.CalculateEndOfPeriod(timeframe.String())
		if err != nil {
			log.Error("failed to calculate expiration time",
				slog.String("timeframe", timeframe.String()),
				slog.String("error", err.Error()))
			return fmt.Errorf("calculate expiration: %w", err)
		}
		expiresAt = endOfPeriod.Unix()
	}

	var marker string
	if score.EventID != "" {
		marker = fmt.Sprintf("score-applied:%s:%s", score.EventID, score.UserID)
	}

	err := upsertScoresScript.Run(ctx, r.client, score.Keys,
		marker, timeframe.String(), int64(appliedScoreRetention.Seconds()), score.UserID, score.Score, expiresAt).Err()
	if err != nil {
		log.Error("failed to update scores",
			slog.String("timeframe", timeframe.String()),
			slog.String("user_id", score.UserID),
			slog.String("error", err.Error()))
		return fmt.Errorf("upsert scores: %w", err)
	}

	return nil
}

const appliedScoreRetention = 7 * 24 * time.Hour

var upsertScoresScript = redis.NewScript(`
	local marker, timeframe, retention = ARGV[1], ARGV[2], ARGV[3]
	local userID, score, expiresAt = ARGV[4], ARGV[5], tonumber(ARGV[6])

	if marker ~= "" and redis.call("SISMEMBER", marker, timeframe) == 1 then
		return 0
	end

	for _, key in ipairs(KEYS) do
		redis.call("ZINCRBY", key, score, userID)
		if expiresAt > 0 and redis.call("TTL", key) == -1 then
			redis.call("EXPIREAT", key, expiresAt)
		end
	end

	if marker ~= "" then
		redis.call("SADD", marker, timeframe)
		redis.call("EXPIRE", marker, retention)
	end
	return 1
`)

func (r *RedisLeaderboardRepository) GetLeaderboard(ctx context.Context, leaderboard *leaderboardscoring.LeaderboardQuery) (leaderboardscoring.LeaderboardQueryResult, error) {
	data, err := r.client.ZRevRangeWithScores(ctx, leaderboard.Key, leaderboard.Start, leaderboard.Stop).Result()
	if err != nil {
		return leaderboardscoring.LeaderboardQueryResult{}, fmt.Errorf("zrevrange: %w", err)
	}

	rows := make([]leaderboardscoring.LeaderboardEntry, 0, len(data))
	for i, entry := range data {
		row := leaderboardscoring.LeaderboardEntry{
			Rank:   leaderboard.Start + int64(i) + 1,
			UserID: fmt.Sprintf("%v", entry.Member),
			Score:  int64(entry.Score),
		}
		rows = append(rows, row)
	}

	return leaderboardscoring.LeaderboardQueryResult{LeaderboardRows: rows}, nil
}

var decrementScoresScript = redis.NewScript(`
	local marker = ARGV[1]
	local userID = ARGV[2]
	local decrement = ARGV[3]

	-- If this processed event was already voided, do nothing.
	if redis.call("EXISTS", marker) == 1 then
		return 0
	end

	-- Decrement the user's score only if the user exists in the leaderboard.
	for _, key in ipairs(KEYS) do
		local current = redis.call("ZSCORE", key, userID)

		if current ~= false then
			redis.call("ZINCRBY", key, decrement, userID)
		end
	end

	-- Mark this processed score event as voided.
	redis.call("SET", marker, "1")

	return 1
`)

func (r *RedisLeaderboardRepository) DecrementScores(ctx context.Context, processedEventID int64, score *leaderboardscoring.UpsertScore) error {
	if score == nil {
		return nil
	}

	if processedEventID <= 0 {
		return fmt.Errorf("invalid processed event id: %d", processedEventID)
	}

	if len(score.Keys) == 0 || score.UserID == "" || score.Score <= 0 {
		return nil
	}

	marker := fmt.Sprintf("score-void:%d", processedEventID)

	_, err := decrementScoresScript.Run(
		ctx,
		r.client,
		score.Keys,
		marker,
		score.UserID,
		-float64(score.Score),
	).Result()
	if err != nil {
		return fmt.Errorf("decrement scores: %w", err)
	}

	return nil
}
