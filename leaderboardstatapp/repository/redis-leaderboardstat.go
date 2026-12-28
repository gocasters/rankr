package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/gocasters/rankr/leaderboardstatapp/service/leaderboardstat"
	types "github.com/gocasters/rankr/type"

	"log/slog"

	"github.com/gocasters/rankr/pkg/leaderboardcache"
	"github.com/gocasters/rankr/pkg/logger"
	"github.com/redis/go-redis/v9"
)

type RedisLeaderboardRepository struct {
	client *redis.Client
}

func NewRedisLeaderboardRepository(client *redis.Client) *RedisLeaderboardRepository {
	return &RedisLeaderboardRepository{
		client: client,
	}
}

func (r *RedisLeaderboardRepository) GetPublicLeaderboardPaginated(ctx context.Context, projectID types.ID, page, pageSize int32) ([]leaderboardstat.UserScoreEntry, int64, error) {
	cacheKey := fmt.Sprintf("public_leaderboard:project:%d:timeframe:daily", projectID)

	if page < 1 {
		page = 1
	}
	start := (page - 1) * pageSize
	stop := start + pageSize - 1

	// Keep the daily refresh from replacing the leaderboard between reads.
	pipe := r.client.TxPipeline()
	count := pipe.ZCard(ctx, cacheKey)
	rows := pipe.ZRevRangeWithScores(ctx, cacheKey, int64(start), int64(stop))
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, 0, fmt.Errorf("read leaderboard snapshot: %w", err)
	}
	results := rows.Val()

	userScores := make([]leaderboardstat.UserScoreEntry, 0, len(results))
	for _, result := range results {
		var uid int
		switch v := result.Member.(type) {
		case string:
			if parsed, err := strconv.Atoi(v); err == nil {
				uid = parsed
			} else {
				continue
			}
		case []byte:
			if parsed, err := strconv.Atoi(string(v)); err == nil {
				uid = parsed
			} else {
				continue
			}
		case int:
			uid = v
		case int64:
			uid = int(v)
		case float64:
			uid = int(v)
		default:
			continue
		}

		userScores = append(userScores, leaderboardstat.UserScoreEntry{
			UserID: uid,
			Score:  result.Score,
		})
	}

	return userScores, count.Val(), nil
}

func (r *RedisLeaderboardRepository) SetPublicLeaderboard(ctx context.Context, projectID types.ID, timeframe string, userScores map[int]float64, ttl time.Duration) error {
	log := logger.L()
	cacheKey := fmt.Sprintf("public_leaderboard:project:%d:timeframe:%s", projectID, timeframe)

	pipe := r.client.TxPipeline()

	pipe.Del(ctx, cacheKey)

	for userID, score := range userScores {
		member := strconv.Itoa(userID)
		pipe.ZAdd(ctx, cacheKey, redis.Z{
			Score:  score,
			Member: member,
		})
	}

	pipe.Expire(ctx, cacheKey, ttl)
	if timeframe == "daily" {
		pipe.Set(ctx, leaderboardcache.FreshnessKey(uint64(projectID)), "1", ttl)
	}

	_, err := pipe.Exec(ctx)
	if err != nil {
		log.Error("Failed to set public leaderboard",
			slog.String("cache_key", cacheKey),
			slog.String("error", err.Error()))
		return fmt.Errorf("failed to set leaderboard: %w", err)
	}

	log.Info("Set public leaderboard successfully",
		slog.String("cache_key", cacheKey),
		slog.Int("user_count", len(userScores)),
		slog.String("ttl", ttl.String()))

	return nil
}
