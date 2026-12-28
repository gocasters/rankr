package rawevent

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/logger"
	eventpb "github.com/gocasters/rankr/protobuf/golang/event/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	eventsFile      = "testdata/events.json"
	legacyGolden    = "testdata/score_events.golden.json"
	rulesV1Golden   = "testdata/score_events.v1.golden.json"
	processedTopic  = "test.processed"
	goldenFileMode  = 0o644
	testLogMaxSize  = 1
	testLogMaxAgeDy = 1
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

var errStoreDown = errors.New("store down")

func TestMain(m *testing.M) {
	if err := logger.Init(logger.Config{
		Level:            "error",
		FileMaxSizeInMB:  testLogMaxSize,
		FileMaxAgeInDays: testLogMaxAgeDy,
	}); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = logger.Close()
	os.Exit(code)
}

type memoryStore struct {
	values    map[string]string
	existsErr error
}

func newMemoryStore() *memoryStore {
	return &memoryStore{values: map[string]string{}}
}

func (m *memoryStore) Exists(_ context.Context, key string) (bool, error) {
	if m.existsErr != nil {
		return false, m.existsErr
	}
	_, ok := m.values[key]
	return ok, nil
}

func (m *memoryStore) SetNX(_ context.Context, key, value string, _ time.Duration) (bool, error) {
	if _, ok := m.values[key]; ok {
		return false, nil
	}
	m.values[key] = value
	return true, nil
}

func (m *memoryStore) Set(_ context.Context, key, value string, _ time.Duration) error {
	m.values[key] = value
	return nil
}

func (m *memoryStore) DeleteIfEqual(_ context.Context, key, value string) error {
	if m.values[key] == value {
		delete(m.values, key)
	}
	return nil
}

type neverVoided struct {
	leaderboardscoring.EventPersistence
}

func (neverVoided) IsVoided(context.Context, string) (bool, error) { return false, nil }

type memoryLeaderboard struct {
	scores map[string]map[string]int64
}

func (m *memoryLeaderboard) UpsertScores(_ context.Context, score *leaderboardscoring.UpsertScore, _ leaderboardscoring.Timeframe) error {
	for _, key := range score.Keys {
		if m.scores[key] == nil {
			m.scores[key] = map[string]int64{}
		}
		m.scores[key][score.UserID] += score.Score
	}
	return nil
}

func (m *memoryLeaderboard) GetLeaderboard(context.Context, *leaderboardscoring.LeaderboardQuery) (leaderboardscoring.LeaderboardQueryResult, error) {
	return leaderboardscoring.LeaderboardQueryResult{}, nil
}

func (m *memoryLeaderboard) DecrementScores(context.Context, int64, *leaderboardscoring.UpsertScore) error {
	return nil
}

func (m *memoryLeaderboard) allTime() map[string]map[string]int64 {
	suffix := ":" + leaderboardscoring.AllTime.String()
	out := map[string]map[string]int64{}
	for key, users := range m.scores {
		if !strings.HasSuffix(key, suffix) {
			continue
		}
		out[key] = maps.Clone(users)
	}
	return out
}

type memoryReviewStore struct {
	pending map[uint64][]leaderboardscoring.PendingReview
	daily   map[string]int64
}

func (m *memoryReviewStore) AddPendingReview(_ context.Context, prID uint64, review leaderboardscoring.PendingReview) error {
	reviews := slices.DeleteFunc(m.pending[prID], func(r leaderboardscoring.PendingReview) bool { return r.ReviewerID == review.ReviewerID })
	m.pending[prID] = append(reviews, review)
	return nil
}

func (m *memoryReviewStore) ListPendingReviews(_ context.Context, prID uint64) ([]leaderboardscoring.PendingReview, error) {
	return slices.Clone(m.pending[prID]), nil
}

func (m *memoryReviewStore) ClearPendingReviews(_ context.Context, prID uint64) error {
	delete(m.pending, prID)
	return nil
}

func (m *memoryReviewStore) CountDailyReview(_ context.Context, reviewerID, prID uint64, day string) (int64, error) {
	dayKey := day + ":" + strconv.FormatUint(reviewerID, 10)
	prKey := dayKey + ":" + strconv.FormatUint(prID, 10)
	if _, counted := m.daily[prKey]; !counted {
		m.daily[dayKey]++
		m.daily[prKey] = m.daily[dayKey]
	}
	return m.daily[prKey], nil
}

type recordingPublisher struct {
	messages [][]byte
}

func (p *recordingPublisher) Publish(_ context.Context, _ string, data []byte) error {
	p.messages = append(p.messages, data)
	return nil
}

type pipeline struct {
	handler     Handler
	store       *memoryStore
	leaderboard *memoryLeaderboard
	publisher   *recordingPublisher
}

func newPipeline() *pipeline {
	return newPipelineWithScorer(leaderboardscoring.NewLegacyScorer())
}

func newPipelineWithScorer(scorer leaderboardscoring.Scorer) *pipeline {
	p := &pipeline{
		store:       newMemoryStore(),
		leaderboard: &memoryLeaderboard{scores: map[string]map[string]int64{}},
		publisher:   &recordingPublisher{},
	}
	svc := leaderboardscoring.NewService(neverVoided{}, p.leaderboard, p.publisher, processedTopic, leaderboardscoring.NewValidator(), scorer)
	checker := &IdempotencyChecker{
		store:  p.store,
		config: Config{PrefixProcessedKey: "processed_events", PrefixLockKey: "lock"},
	}
	p.handler = NewHandler(svc, checker)
	return p
}

type scoreEvent struct {
	EventID   string `json:"event_id"`
	EventName string `json:"event_name"`
	UserID    string `json:"user_id"`
	Score     int64  `json:"score"`
}

type goldenResult struct {
	ScoreEvents        []scoreEvent                `json:"score_events"`
	AllTimeLeaderboard map[string]map[string]int64 `json:"all_time_leaderboard"`
}

type recordedEvent struct {
	id      string
	payload []byte
}

func loadEvents(t *testing.T) []recordedEvent {
	t.Helper()
	raw, err := os.ReadFile(eventsFile)
	require.NoError(t, err)

	var items []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &items))

	events := make([]recordedEvent, 0, len(items))
	for _, item := range items {
		var ev eventpb.Event
		require.NoError(t, protojson.Unmarshal(item, &ev))
		payload, err := proto.Marshal(&ev)
		require.NoError(t, err)
		events = append(events, recordedEvent{id: ev.GetId(), payload: payload})
	}
	return events
}

func (p *pipeline) replay(t *testing.T, events []recordedEvent) []scoreEvent {
	t.Helper()
	scored := make([]scoreEvent, 0, len(events))
	for _, ev := range events {
		before := len(p.publisher.messages)
		require.NoError(t, p.handler.HandleEvent(message.NewMessage(ev.id, ev.payload)))
		for _, data := range p.publisher.messages[before:] {
			var pse leaderboardscoring.ProcessedScoreEvent
			require.NoError(t, json.Unmarshal(data, &pse))
			scored = append(scored, scoreEvent{
				EventID:   ev.id,
				EventName: string(pse.EventName),
				UserID:    pse.UserID,
				Score:     pse.Score,
			})
		}
	}
	return scored
}

func TestScoreEventsGolden(t *testing.T) {
	shadow, err := leaderboardscoring.NewScorer(
		leaderboardscoring.ScoringConfig{V1: leaderboardscoring.ScoringModeShadow},
		&memoryReviewStore{pending: map[uint64][]leaderboardscoring.PendingReview{}, daily: map[string]int64{}},
	)
	require.NoError(t, err)

	tests := []struct {
		name   string
		scorer leaderboardscoring.Scorer
		golden string
	}{
		{name: "legacy", scorer: leaderboardscoring.NewLegacyScorer(), golden: legacyGolden},
		{name: "shadow keeps legacy scores", scorer: shadow, golden: legacyGolden},
		{name: "rules v1", scorer: leaderboardscoring.NewRulesV1Scorer(&memoryReviewStore{pending: map[uint64][]leaderboardscoring.PendingReview{}, daily: map[string]int64{}}, nil), golden: rulesV1Golden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newPipelineWithScorer(tt.scorer)
			got := goldenResult{
				ScoreEvents:        p.replay(t, loadEvents(t)),
				AllTimeLeaderboard: p.leaderboard.allTime(),
			}

			encoded, err := json.MarshalIndent(got, "", "  ")
			require.NoError(t, err)
			encoded = append(encoded, '\n')

			if *update {
				require.NoError(t, os.WriteFile(tt.golden, encoded, goldenFileMode))
			}

			want, err := os.ReadFile(tt.golden)
			require.NoError(t, err, "run go test -run TestScoreEventsGolden -update to create the golden file")
			require.Equal(t, string(want), string(encoded))
		})
	}
}

func TestReplayTwiceYieldsSameLeaderboard(t *testing.T) {
	p := newPipeline()
	events := loadEvents(t)

	first := p.replay(t, events)
	require.NotEmpty(t, first)
	afterFirst := p.leaderboard.allTime()
	publishedFirst := len(p.publisher.messages)

	second := p.replay(t, events)

	require.Empty(t, second)
	require.Equal(t, afterFirst, p.leaderboard.allTime())
	require.Equal(t, publishedFirst, len(p.publisher.messages))
}

func TestReplayDuplicateEventIDScoresOnce(t *testing.T) {
	p := newPipeline()
	events := loadEvents(t)

	seen := map[string]int{}
	for _, ev := range p.replay(t, events) {
		seen[ev.EventID]++
	}

	for id, count := range seen {
		require.Equalf(t, 1, count, "event %s scored %d times", id, count)
	}
	require.Less(t, len(seen), len(events))
}

func TestReplayStoreErrorIsNackedAndNotScored(t *testing.T) {
	p := newPipeline()
	p.store.existsErr = errStoreDown
	ev := loadEvents(t)[0]

	err := p.handler.HandleEvent(message.NewMessage(ev.id, ev.payload))

	require.ErrorIs(t, err, errStoreDown)
	require.Empty(t, p.publisher.messages)
	require.Empty(t, p.leaderboard.scores)
}

func TestReplayLockedEventIsNackedAndNotScored(t *testing.T) {
	p := newPipeline()
	ev := loadEvents(t)[0]
	p.store.values[p.handler.idempotencyChecker.lockKey(ev.id)] = "other-worker"

	err := p.handler.HandleEvent(message.NewMessage(ev.id, ev.payload))

	require.ErrorIs(t, err, ErrEventLocked)
	require.Empty(t, p.publisher.messages)
	require.Empty(t, p.leaderboard.scores)
}
