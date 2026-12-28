package leaderboardscoring_test

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
)

var errInjected = errors.New("injected failure")

type twoAwardScorer struct{}

func (twoAwardScorer) Score(context.Context, *leaderboardscoring.EventRequest) ([]leaderboardscoring.Award, error) {
	return []leaderboardscoring.Award{{UserID: "7", Points: 10}, {UserID: "8", Points: 3}}, nil
}

type flakyPublisher struct {
	failOnCall int
	calls      int
	events     []leaderboardscoring.ProcessedScoreEvent
}

func (p *flakyPublisher) Publish(_ context.Context, _ string, data []byte) error {
	p.calls++
	if p.calls == p.failOnCall {
		return errInjected
	}
	var event leaderboardscoring.ProcessedScoreEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return err
	}
	p.events = append(p.events, event)
	return nil
}

type flakyCache struct {
	leaderboardscoring.LeaderboardCache
	failOnCall int
	applyFirst bool
	calls      int
}

func (c *flakyCache) UpsertScores(ctx context.Context, score *leaderboardscoring.UpsertScore, tf leaderboardscoring.Timeframe) error {
	c.calls++
	if c.calls != c.failOnCall {
		return c.LeaderboardCache.UpsertScores(ctx, score, tf)
	}
	if c.applyFirst {
		if err := c.LeaderboardCache.UpsertScores(ctx, score, tf); err != nil {
			return err
		}
	}
	return errInjected
}

func (suite *IntegrationTestSuite) TestScoreOnce_WhenEventIsRetried() {
	for _, tt := range []struct {
		name         string
		publishFails int
		cacheFails   int
		cacheApplies bool
		wantErr      error
	}{
		{name: "publish fails", publishFails: 1, wantErr: errInjected},
		{name: "failure between two timeframes", cacheFails: 3, wantErr: errInjected},
		{name: "redis applies the score but the reply is lost", cacheFails: 2, cacheApplies: true, wantErr: errInjected},
		{name: "failure between two awards", publishFails: 2, wantErr: errInjected},
		{name: "processed marker is not saved"},
	} {
		suite.Run(tt.name, func() {
			suite.SetupTest()
			publisher := &flakyPublisher{failOnCall: tt.publishFails}
			cache := &flakyCache{LeaderboardCache: suite.leaderboard, failOnCall: tt.cacheFails, applyFirst: tt.cacheApplies}
			service := leaderboardscoring.NewService(suite.persistence, cache, publisher, "processed", leaderboardscoring.NewValidator(), twoAwardScorer{})
			event := &leaderboardscoring.EventRequest{
				ID: "source-1", UserID: "7", EventName: leaderboardscoring.PullRequestClosed.String(),
				RepositoryID: 42, RepositoryName: "repo", Timestamp: time.Now().UTC(),
				Payload: leaderboardscoring.PullRequestClosedPayload{UserID: 7, PrID: 1, Merged: true},
			}

			suite.Require().ErrorIs(service.ProcessScoreEvent(suite.ctx, event), tt.wantErr)
			suite.Require().NoError(service.ProcessScoreEvent(suite.ctx, event))

			suite.Require().NotEmpty(publisher.events)
			for _, published := range publisher.events {
				suite.NotEmpty(published.RedisKeys)
				for _, key := range published.RedisKeys {
					score, err := suite.redisClient.ZScore(suite.ctx, key, published.UserID).Result()
					suite.Require().NoError(err)
					suite.Equal(float64(published.Score), score, "%s user %s", key, published.UserID)
				}
			}

			for _, published := range publisher.events {
				suite.Require().NoError(suite.persistence.AddProcessedScoreEvents(suite.ctx, []leaderboardscoring.ProcessedScoreEvent{published}))
			}
			suite.Require().NoError(suite.persistence.AddProcessedScoreEvents(suite.ctx, append(publisher.events, publisher.events...)))
			stored, err := suite.persistence.ListProcessedScoreEventsBySourceEventId(suite.ctx, event.ID)
			suite.Require().NoError(err)
			points := map[string]int64{}
			for _, row := range stored {
				points[row.UserID] += row.Score
			}
			suite.Len(stored, 2)
			suite.Equal(map[string]int64{"7": 10, "8": 3}, points)
		})
	}
}
