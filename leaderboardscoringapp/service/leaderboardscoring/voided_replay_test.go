package leaderboardscoring

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type countingScorer struct{ calls int }

func (s *countingScorer) Score(context.Context, *EventRequest) ([]Award, error) {
	s.calls++
	return []Award{{UserID: "7", Points: 10}}, nil
}

func TestProcessScoreEventChecksVoidBeforeScoring(t *testing.T) {
	errDatabaseDown := errors.New("database down")
	tests := []struct {
		name        string
		persistence *voidPersistenceStub
		wantErr     error
		wantScored  bool
	}{
		{name: "voided event is skipped", persistence: &voidPersistenceStub{voided: true}},
		{name: "failed check is returned for retry", persistence: &voidPersistenceStub{voidedErr: errDatabaseDown}, wantErr: errDatabaseDown},
		{name: "event that is not voided scores", persistence: &voidPersistenceStub{}, wantScored: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache, publisher, scorer := &recordingCache{}, &recordingPublisher{}, &countingScorer{}
			service := NewService(tt.persistence, cache, publisher, "processed", NewValidator(), scorer)

			err := service.ProcessScoreEvent(context.Background(), &EventRequest{
				ID: "source-1", UserID: "7", EventName: PullRequestClosed.String(),
				RepositoryID: 42, RepositoryName: "repo", Timestamp: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC),
				Payload: PullRequestClosedPayload{UserID: 7, PrID: 1, Merged: true},
			})

			require.ErrorIs(t, err, tt.wantErr)
			require.Equal(t, "source-1", tt.persistence.checkedID)
			if !tt.wantScored {
				require.Zero(t, scorer.calls)
				require.Empty(t, cache.keys)
				require.Empty(t, publisher.events)
				return
			}
			require.Equal(t, 1, scorer.calls)
			require.NotEmpty(t, cache.keys)
			require.Len(t, publisher.events, 1)
		})
	}
}
