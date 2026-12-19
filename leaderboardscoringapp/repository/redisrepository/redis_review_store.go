package redisrepository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/redis/go-redis/v9"
)

const reviewRetention = 90 * 24 * time.Hour

type RedisReviewStore struct {
	client *redis.Client
}

func NewRedisReviewStore(client *redis.Client) leaderboardscoring.ReviewStore {
	return &RedisReviewStore{client: client}
}

func (s *RedisReviewStore) AddPendingReview(ctx context.Context, prID uint64, review leaderboardscoring.PendingReview) error {
	key := pendingReviewsKey(prID)

	_, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.ZAddGT(ctx, key, redis.Z{
			Score:  float64(review.ReviewedAt.UnixMicro()),
			Member: strconv.FormatUint(review.ReviewerID, 10),
		})
		pipe.Expire(ctx, key, reviewRetention)
		return nil
	})
	if err != nil {
		return fmt.Errorf("add pending review for pull request %d: %w", prID, err)
	}

	return nil
}

func (s *RedisReviewStore) ListPendingReviews(ctx context.Context, prID uint64) ([]leaderboardscoring.PendingReview, error) {
	entries, err := s.client.ZRangeWithScores(ctx, pendingReviewsKey(prID), 0, -1).Result()
	if err != nil {
		return nil, fmt.Errorf("list pending reviews for pull request %d: %w", prID, err)
	}

	reviews := make([]leaderboardscoring.PendingReview, 0, len(entries))
	for _, entry := range entries {
		reviewerID, err := strconv.ParseUint(fmt.Sprint(entry.Member), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse reviewer id for pull request %d: %w", prID, err)
		}
		reviews = append(reviews, leaderboardscoring.PendingReview{
			ReviewerID: reviewerID,
			ReviewedAt: time.UnixMicro(int64(entry.Score)).UTC(),
		})
	}

	return reviews, nil
}

func (s *RedisReviewStore) ClearPendingReviews(ctx context.Context, prID uint64) error {
	if err := s.client.Del(ctx, pendingReviewsKey(prID)).Err(); err != nil {
		return fmt.Errorf("clear pending reviews for pull request %d: %w", prID, err)
	}

	return nil
}

var countDailyReviewScript = redis.NewScript(`
	local position = redis.call("HGET", KEYS[1], ARGV[1])
	if not position then
		position = redis.call("HLEN", KEYS[1]) + 1
		redis.call("HSET", KEYS[1], ARGV[1], position)
	end
	redis.call("EXPIRE", KEYS[1], ARGV[2])
	return tonumber(position)
`)

func (s *RedisReviewStore) CountDailyReview(ctx context.Context, reviewerID, prID uint64, day string) (int64, error) {
	key := fmt.Sprintf("scoring:v1:daily_reviews:%d:%s", reviewerID, day)

	position, err := countDailyReviewScript.Run(ctx, s.client, []string{key}, prID, int64(reviewRetention.Seconds())).Int64()
	if err != nil {
		return 0, fmt.Errorf("count daily review of reviewer %d on %s: %w", reviewerID, day, err)
	}

	return position, nil
}

func pendingReviewsKey(prID uint64) string {
	return fmt.Sprintf("scoring:v1:pending_reviews:%d", prID)
}
