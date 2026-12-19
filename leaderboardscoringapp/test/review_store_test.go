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

	for range 2 {
		reviews, err := store.ListPendingReviews(suite.ctx, reviewedPRID)
		suite.Require().NoError(err)
		suite.ElementsMatch([]leaderboardscoring.PendingReview{latest, other}, reviews)
	}

	suite.Require().NoError(store.ClearPendingReviews(suite.ctx, reviewedPRID))
	reviews, err := store.ListPendingReviews(suite.ctx, reviewedPRID)
	suite.Require().NoError(err)
	suite.Empty(reviews)

	reviews, err = store.ListPendingReviews(suite.ctx, reviewedPRID+1)
	suite.Require().NoError(err)
	suite.Equal([]leaderboardscoring.PendingReview{otherPR}, reviews)
}

func (suite *IntegrationTestSuite) TestReviewStore_WithoutPendingReviews() {
	store := redisrepository.NewRedisReviewStore(suite.redisClient)

	suite.Require().NoError(store.ClearPendingReviews(suite.ctx, reviewedPRID))
	reviews, err := store.ListPendingReviews(suite.ctx, reviewedPRID)

	suite.Require().NoError(err)
	suite.Empty(reviews)
}

func (suite *IntegrationTestSuite) TestReviewStore_ConcurrentCountsGetDistinctPositions() {
	const pullRequests, attempts = 10, 3
	store := redisrepository.NewRedisReviewStore(suite.redisClient)

	var wg sync.WaitGroup
	var positions [pullRequests][attempts]int64
	var errs [pullRequests][attempts]error
	for pr := range pullRequests {
		for attempt := range attempts {
			wg.Add(1)
			go func() {
				defer wg.Done()
				positions[pr][attempt], errs[pr][attempt] = store.CountDailyReview(suite.ctx, 7, uint64(pr), "2026-12-01")
			}()
		}
	}
	wg.Wait()

	seen := map[int64]struct{}{}
	for pr := range pullRequests {
		for attempt := range attempts {
			suite.Require().NoError(errs[pr][attempt])
			suite.Equal(positions[pr][0], positions[pr][attempt])
		}
		suite.LessOrEqual(positions[pr][0], int64(pullRequests))
		seen[positions[pr][0]] = struct{}{}
	}
	suite.Len(seen, pullRequests)
}

func (suite *IntegrationTestSuite) TestReviewStore_CountsPullRequestsPerReviewerAndDay() {
	store := redisrepository.NewRedisReviewStore(suite.redisClient)

	for _, step := range []struct {
		reviewerID uint64
		prID       uint64
		day        string
		want       int64
	}{
		{reviewerID: 7, prID: 1, day: "2026-12-01", want: 1},
		{reviewerID: 7, prID: 2, day: "2026-12-01", want: 2},
		{reviewerID: 7, prID: 1, day: "2026-12-01", want: 1},
		{reviewerID: 7, prID: 3, day: "2026-12-02", want: 1},
		{reviewerID: 8, prID: 1, day: "2026-12-01", want: 1},
		{reviewerID: 7, prID: 4, day: "2026-12-01", want: 3},
	} {
		count, err := store.CountDailyReview(suite.ctx, step.reviewerID, step.prID, step.day)
		suite.Require().NoError(err)
		suite.Equal(step.want, count)
	}
}

func (suite *IntegrationTestSuite) TestReviewStore_KeysExpireAfterLateMergeWindow() {
	const lateMergeWindow = 30 * 24 * time.Hour
	store := redisrepository.NewRedisReviewStore(suite.redisClient)
	suite.Require().NoError(store.AddPendingReview(suite.ctx, reviewedPRID,
		leaderboardscoring.PendingReview{ReviewerID: 7, ReviewedAt: reviewedAt}))
	_, err := store.CountDailyReview(suite.ctx, 7, reviewedPRID, "2026-12-01")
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
