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

func (s *RedisReviewStore) TakePendingReviews(ctx context.Context, prID uint64) ([]leaderboardscoring.PendingReview, error) {
	key := pendingReviewsKey(prID)

	var entries *redis.ZSliceCmd
	_, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		entries = pipe.ZRangeWithScores(ctx, key, 0, -1)
		pipe.Del(ctx, key)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("take pending reviews for pull request %d: %w", prID, err)
	}

	reviews := make([]leaderboardscoring.PendingReview, 0, len(entries.Val()))
	for _, entry := range entries.Val() {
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

func (s *RedisReviewStore) IncrementDailyReviews(ctx context.Context, reviewerID uint64, day string) (int64, error) {
	key := fmt.Sprintf("scoring:v1:daily_reviews:%d:%s", reviewerID, day)

	var count *redis.IntCmd
	_, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		count = pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, reviewRetention)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("increment daily reviews for reviewer %d on %s: %w", reviewerID, day, err)
	}

	return count.Val(), nil
}

func pendingReviewsKey(prID uint64) string {
	return fmt.Sprintf("scoring:v1:pending_reviews:%d", prID)
}
