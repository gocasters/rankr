package leaderboardscoring_test

import (
	"sync"
	"time"

	"github.com/gocasters/rankr/leaderboardscoringapp/repository/redisrepository"
	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
)

const reviewedPRID uint64 = 42

var reviewedAt = time.Date(2026, time.December, 1, 10, 0, 0, 123456000, time.UTC)

func (suite *IntegrationTestSuite) TestReviewStore_KeepsLatestReviewPerReviewer() {
	store := redisrepository.NewRedisReviewStore(suite.redisClient)
	latest := leaderboardscoring.PendingReview{ReviewerID: 7, ReviewedAt: reviewedAt.Add(time.Hour)}
	other := leaderboardscoring.PendingReview{ReviewerID: 8, ReviewedAt: reviewedAt}
	otherPR := leaderboardscoring.PendingReview{ReviewerID: 9, ReviewedAt: reviewedAt}

	for _, review := range []leaderboardscoring.PendingReview{
		{ReviewerID: 7, ReviewedAt: reviewedAt},
		latest,
		latest,
		{ReviewerID: 7, ReviewedAt: reviewedAt},
		other,
	} {
		suite.Require().NoError(store.AddPendingReview(suite.ctx, reviewedPRID, review))
	}
	suite.Require().NoError(store.AddPendingReview(suite.ctx, reviewedPRID+1, otherPR))

	reviews, err := store.TakePendingReviews(suite.ctx, reviewedPRID)
	suite.Require().NoError(err)
	suite.ElementsMatch([]leaderboardscoring.PendingReview{latest, other}, reviews)

	reviews, err = store.TakePendingReviews(suite.ctx, reviewedPRID)
	suite.Require().NoError(err)
	suite.Empty(reviews)

	reviews, err = store.TakePendingReviews(suite.ctx, reviewedPRID+1)
	suite.Require().NoError(err)
	suite.Equal([]leaderboardscoring.PendingReview{otherPR}, reviews)
}

func (suite *IntegrationTestSuite) TestReviewStore_TakeWithoutPendingReviews() {
	store := redisrepository.NewRedisReviewStore(suite.redisClient)

	reviews, err := store.TakePendingReviews(suite.ctx, reviewedPRID)

	suite.Require().NoError(err)
	suite.Empty(reviews)
}

func (suite *IntegrationTestSuite) TestReviewStore_ConcurrentTakesReturnReviewOnce() {
	const takers = 20
	store := redisrepository.NewRedisReviewStore(suite.redisClient)
	suite.Require().NoError(store.AddPendingReview(suite.ctx, reviewedPRID,
		leaderboardscoring.PendingReview{ReviewerID: 7, ReviewedAt: reviewedAt}))

	var wg sync.WaitGroup
	taken := make([]int, takers)
	errs := make([]error, takers)
	for i := range takers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reviews, err := store.TakePendingReviews(suite.ctx, reviewedPRID)
			taken[i], errs[i] = len(reviews), err
		}()
	}
	wg.Wait()

	total := 0
	for i := range takers {
		suite.Require().NoError(errs[i])
		total += taken[i]
	}
	suite.Equal(1, total)
}

func (suite *IntegrationTestSuite) TestReviewStore_CountsPerReviewerAndDay() {
	store := redisrepository.NewRedisReviewStore(suite.redisClient)

	for _, step := range []struct {
		reviewerID uint64
		day        string
		want       int64
	}{
		{reviewerID: 7, day: "2026-12-01", want: 1},
		{reviewerID: 7, day: "2026-12-01", want: 2},
		{reviewerID: 7, day: "2026-12-02", want: 1},
		{reviewerID: 8, day: "2026-12-01", want: 1},
		{reviewerID: 7, day: "2026-12-01", want: 3},
	} {
		count, err := store.IncrementDailyReviews(suite.ctx, step.reviewerID, step.day)
		suite.Require().NoError(err)
		suite.Equal(step.want, count)
	}
}

func (suite *IntegrationTestSuite) TestReviewStore_KeysExpireAfterLateMergeWindow() {
	const lateMergeWindow = 30 * 24 * time.Hour
	store := redisrepository.NewRedisReviewStore(suite.redisClient)
	suite.Require().NoError(store.AddPendingReview(suite.ctx, reviewedPRID,
		leaderboardscoring.PendingReview{ReviewerID: 7, ReviewedAt: reviewedAt}))
	_, err := store.IncrementDailyReviews(suite.ctx, 7, "2026-12-01")
	suite.Require().NoError(err)

	keys, err := suite.redisClient.Keys(suite.ctx, "*").Result()
	suite.Require().NoError(err)
	suite.Require().Len(keys, 2)
	for _, key := range keys {
		ttl, err := suite.redisClient.TTL(suite.ctx, key).Result()
		suite.Require().NoError(err)
		suite.Greater(ttl, lateMergeWindow, key)
	}
}
