package leaderboardscoring

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/gocasters/rankr/pkg/logger"
	"github.com/stretchr/testify/require"
)

type recordingCache struct{ keys []string }

func (c *recordingCache) UpsertScores(_ context.Context, s *UpsertScore, _ Timeframe) error {
	c.keys = append(c.keys, s.Keys...)
	return nil
}

func (c *recordingCache) GetLeaderboard(context.Context, *LeaderboardQuery) (LeaderboardQueryResult, error) {
	return LeaderboardQueryResult{}, nil
}

// Scoring an event must never decrement; fail loudly if it does.
func (c *recordingCache) DecrementScores(context.Context, int64, *UpsertScore) error {
	return errors.New("unexpected DecrementScores call")
}

type recordingPublisher struct{ events []ProcessedScoreEvent }

func (p *recordingPublisher) Publish(_ context.Context, _ string, data []byte) error {
	var e ProcessedScoreEvent
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	p.events = append(p.events, e)
	return nil
}

// A late or replayed event is scored in the periods it happened in, not in the
// periods it was processed in (stage put October events into December days).
func TestProcessScoreEventBucketsByEventTime(t *testing.T) {
	require.NoError(t, logger.Init(logger.Config{Level: "error"}))
	at := time.Date(2025, 3, 4, 12, 0, 0, 0, time.Local)
	cache, pub := &recordingCache{}, &recordingPublisher{}
	persistence := &fakeEventPersistence{voided: false}
	s := NewService(persistence, cache, pub, "processed", NewValidator(), newScorer(nil))

	req := &EventRequest{
		ID: "evt-1", UserID: "7", EventName: PullRequestClosed.String(),
		RepositoryID: 42, RepositoryName: "repo", Timestamp: at.UTC(),
		Payload: PullRequestClosedPayload{UserID: 7, PrID: 1, Merged: true},
	}
	require.NoError(t, s.ProcessScoreEvent(context.Background(), req))

	require.Subset(t, cache.keys, []string{
		"leaderboard:42:all_time",
		"leaderboard:42:yearly:2025",
		"leaderboard:42:monthly:2025-03",
		"leaderboard:42:weekly:2025-W10",
		"leaderboard:42:daily:2025-03-04",
		"leaderboard:global:yearly:2025",
		"leaderboard:global:monthly:2025-03",
		"leaderboard:global:weekly:2025-W10",
		"leaderboard:global:daily:2025-03-04",
	})
	require.NotEmpty(t, pub.events)
	for _, e := range pub.events {
		require.True(t, at.Equal(e.Timestamp), "processed event keeps the event time, got %s", e.Timestamp)
	}
}

type fakeEventPersistence struct {
	EventPersistence
	voided  bool
	voidErr error
}

func (p *fakeEventPersistence) IsVoided(_ context.Context, _ string) (bool, error) {
	return p.voided, p.voidErr
}

func TestProcessScoreEventSkipsVoidedEvent(t *testing.T) {
	require.NoError(t, logger.Init(logger.Config{Level: "error"}))

	persistence := &fakeEventPersistence{
		voided: true,
	}
	cache := &recordingCache{}
	pub := &recordingPublisher{}

	s := NewService(persistence, cache, pub, "processed", NewValidator(), newScorer(nil))

	req := &EventRequest{
		ID:             "evt-voided",
		UserID:         "7",
		EventName:      PullRequestClosed.String(),
		RepositoryID:   42,
		RepositoryName: "repo",
		Timestamp:      time.Now().UTC(),
		Payload:        PullRequestClosedPayload{UserID: 7, PrID: 1, Merged: true},
	}

	require.NoError(t, s.ProcessScoreEvent(context.Background(), req))

	require.Empty(t, cache.keys)
	require.Empty(t, pub.events)
}

func TestProcessScoreEventReturnsVoidLookupErrorWithoutSideEffects(t *testing.T) {
	require.NoError(t, logger.Init(logger.Config{Level: "error"}))

	lookupErr := errors.New("void status unavailable")
	persistence := &fakeEventPersistence{voidErr: lookupErr}
	cache := &recordingCache{}
	pub := &recordingPublisher{}
	s := NewService(persistence, cache, pub, "processed", NewValidator(), newScorer(nil))
	req := &EventRequest{
		ID: "evt-lookup-error", UserID: "7", EventName: PullRequestClosed.String(),
		RepositoryID: 42, RepositoryName: "repo", Timestamp: time.Now().UTC(),
		Payload: PullRequestClosedPayload{UserID: 7, PrID: 1, Merged: true},
	}

	err := s.ProcessScoreEvent(context.Background(), req)

	require.ErrorIs(t, err, lookupErr)
	require.Empty(t, cache.keys)
	require.Empty(t, pub.events)
}
