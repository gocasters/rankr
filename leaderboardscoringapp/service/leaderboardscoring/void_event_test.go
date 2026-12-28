package leaderboardscoring

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/gocasters/rankr/pkg/logger"
	"github.com/gocasters/rankr/type"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	if err := logger.Init(logger.Config{Level: "error", FilePath: "test.log", FileMaxSizeInMB: 1, FileMaxAgeInDays: 1}); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = logger.Close()
	os.Exit(code)
}

type voidPersistenceStub struct {
	voided    bool
	voidedErr error
	events    []ProcessedScoreEvent
	listErr   error
	createErr error
	updateErr error
	checkedID string
	listedID  string
	created   []ScoreEventVoid
	updated   []string
}

func (p *voidPersistenceStub) RecentScores(context.Context, int64) ([]RecentScore, error) {
	panic("unexpected RecentScores call")
}

func (p *voidPersistenceStub) AddProcessedScoreEvents(context.Context, []ProcessedScoreEvent) error {
	return nil
}
func (p *voidPersistenceStub) GetVCSUserScoreBreakdown(context.Context, string) (ScoreBreakdown, error) {
	return ScoreBreakdown{}, nil
}
func (p *voidPersistenceStub) ListProcessedScoreEventsBySourceEventId(_ context.Context, id string) ([]ProcessedScoreEvent, error) {
	p.listedID = id
	return p.events, p.listErr
}
func (p *voidPersistenceStub) IsVoided(_ context.Context, id string) (bool, error) {
	p.checkedID = id
	return p.voided, p.voidedErr
}
func (p *voidPersistenceStub) CreateScoreEventVoid(_ context.Context, v ScoreEventVoid) error {
	p.created = append(p.created, v)
	return p.createErr
}
func (p *voidPersistenceStub) UpdateRedisSyncedScoreEventVoid(_ context.Context, id string) error {
	p.updated = append(p.updated, id)
	return p.updateErr
}
func (p *voidPersistenceStub) GetScoreEventVoid(context.Context, string) (ScoreEventVoid, error) {
	return ScoreEventVoid{}, nil
}
func (p *voidPersistenceStub) ListPendingScoreEventVoids(context.Context) ([]ScoreEventVoid, error) {
	return nil, nil
}
func (p *voidPersistenceStub) AddSnapshot(context.Context, []SnapshotRow) error { return nil }

type voidLeaderboardStub struct {
	calls []struct {
		id    int64
		score UpsertScore
	}
	err error
}

func (l *voidLeaderboardStub) UpsertScores(context.Context, *UpsertScore, Timeframe) error {
	return nil
}
func (l *voidLeaderboardStub) GetLeaderboard(context.Context, *LeaderboardQuery) (LeaderboardQueryResult, error) {
	return LeaderboardQueryResult{}, nil
}
func (l *voidLeaderboardStub) DecrementScores(_ context.Context, id int64, score *UpsertScore) error {
	l.calls = append(l.calls, struct {
		id    int64
		score UpsertScore
	}{id: id, score: *score})
	return l.err
}

func voidTestService(p *voidPersistenceStub, l *voidLeaderboardStub) *Service {
	return NewService(p, l, nil, "", NewValidator(), NewLegacyScorer())
}

func validVoidRequest() VoidScoreEventRequest {
	return VoidScoreEventRequest{SourceEventID: "source-1", Actor: types.ID(42), Reason: "suspicious"}
}

func voidTestEvents() []ProcessedScoreEvent {
	return []ProcessedScoreEvent{
		{ID: 11, SourceEventID: "source-1", UserID: "u1", Score: 3, RedisKeys: []string{"lb:a", "lb:b"}},
		{ID: 12, SourceEventID: "source-1", UserID: "u2", Score: 5, RedisKeys: []string{"lb:a"}},
	}
}

func TestVoidEventSuccess(t *testing.T) {
	p, l := &voidPersistenceStub{events: voidTestEvents()}, &voidLeaderboardStub{}
	err := voidTestService(p, l).VoidEvent(context.Background(), validVoidRequest())
	require.NoError(t, err)
	require.Equal(t, "source-1", p.checkedID)
	require.Equal(t, "source-1", p.listedID)
	require.Equal(t, []ScoreEventVoid{{SourceEventID: "source-1", ActorID: types.ID(42), Reason: "suspicious"}}, p.created)
	require.Len(t, l.calls, 2)
	require.Equal(t, int64(11), l.calls[0].id)
	require.Equal(t, UpsertScore{Keys: []string{"lb:a", "lb:b"}, UserID: "u1", Score: 3}, l.calls[0].score)
	require.Equal(t, int64(12), l.calls[1].id)
	require.Equal(t, UpsertScore{Keys: []string{"lb:a"}, UserID: "u2", Score: 5}, l.calls[1].score)
	require.Equal(t, []string{"source-1"}, p.updated)
}

func TestVoidEventDoesNotCreateOrReverseWhenUnavailable(t *testing.T) {
	tests := []struct {
		name string
		p    *voidPersistenceStub
		want error
	}{
		{name: "no processed events", p: &voidPersistenceStub{}, want: ErrScoreEventNotFound},
		{name: "already voided", p: &voidPersistenceStub{voided: true, events: voidTestEvents()}, want: ErrScoreEventAlreadyVoided},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := &voidLeaderboardStub{}
			err := voidTestService(tt.p, l).VoidEvent(context.Background(), validVoidRequest())
			require.ErrorIs(t, err, tt.want)
			require.Empty(t, tt.p.created)
			require.Empty(t, l.calls)
			require.Empty(t, tt.p.updated)
		})
	}
}

func TestVoidEventDuplicateInsertRace(t *testing.T) {
	p := &voidPersistenceStub{events: voidTestEvents(), createErr: ErrScoreEventAlreadyVoided}
	l := &voidLeaderboardStub{}
	err := voidTestService(p, l).VoidEvent(context.Background(), validVoidRequest())
	require.ErrorIs(t, err, ErrScoreEventAlreadyVoided)
	require.Len(t, p.created, 1)
	require.Empty(t, l.calls)
	require.Empty(t, p.updated)
}

func TestVoidEventRedisFailureLeavesVoidPending(t *testing.T) {
	redisErr := errors.New("redis unavailable")
	p, l := &voidPersistenceStub{events: voidTestEvents()}, &voidLeaderboardStub{err: redisErr}
	err := voidTestService(p, l).VoidEvent(context.Background(), validVoidRequest())
	require.ErrorIs(t, err, redisErr)
	require.Len(t, l.calls, 1)
	require.Empty(t, p.updated)
}

func TestRetryPendingVoid(t *testing.T) {
	tests := []struct {
		name        string
		redisErr    error
		wantErr     error
		wantUpdated bool
	}{
		{name: "success", wantUpdated: true},
		{name: "redis failure", redisErr: errors.New("redis unavailable"), wantErr: errors.New("redis unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, l := &voidPersistenceStub{events: voidTestEvents()}, &voidLeaderboardStub{err: tt.redisErr}
			err := voidTestService(p, l).RetryPendingVoid(context.Background(), "source-1")
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.redisErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, "source-1", p.listedID)
			wantCalls := 2
			if tt.redisErr != nil {
				wantCalls = 1
			}
			require.Len(t, l.calls, wantCalls)
			require.Equal(t, tt.wantUpdated, len(p.updated) == 1)
		})
	}
}
