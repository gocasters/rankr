package leaderboardscoring

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const mergerID uint64 = 900

func mergedByOther(author uint64) *EventRequest {
	req := closed(1, author, true)
	req.ID = "source-1"
	req.UserID = "900"
	req.EventName = PullRequestClosed.String()
	return req
}

func newMemoryReviewStore(err error) *memoryReviewStore {
	return &memoryReviewStore{pending: map[uint64][]PendingReview{1: {{ReviewerID: mergerID}}}, daily: map[string]int64{}, err: err}
}

func TestNewScorerSelectsMode(t *testing.T) {
	legacy := scoreAll(t, NewLegacyScorer(), mergedByOther(authorID))
	require.NotEmpty(t, legacy)
	v1 := scoreAll(t, NewRulesV1Scorer(newMemoryReviewStore(nil), nil), mergedByOther(authorID))
	require.NotEqual(t, legacy, v1)

	tests := []struct {
		name        string
		mode        ScoringMode
		want        []Award
		wantV1Calls bool
	}{
		{name: "unset means off", mode: "", want: legacy},
		{name: "off", mode: ScoringModeOff, want: legacy},
		{name: "shadow", mode: ScoringModeShadow, want: legacy, wantV1Calls: true},
		{name: "on", mode: ScoringModeOn, want: v1, wantV1Calls: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newMemoryReviewStore(nil)
			scorer, err := NewScorer(ScoringConfig{V1: tt.mode}, store)
			require.NoError(t, err)

			require.Equal(t, tt.want, scoreAll(t, scorer, mergedByOther(authorID)))
			require.Equal(t, tt.wantV1Calls, len(store.pending) == 0)
		})
	}
}

func TestNewScorerRejectsUnknownMode(t *testing.T) {
	_, err := NewScorer(ScoringConfig{V1: "enabled"}, newMemoryReviewStore(nil))
	require.ErrorIs(t, err, ErrUnknownScoringMode)
}

func TestNewScorerRejectsInvalidExcludedAccount(t *testing.T) {
	_, err := NewScorer(ScoringConfig{V1: ScoringModeShadow, ExcludedAccountIDs: "1,dependabot"}, newMemoryReviewStore(nil))
	require.ErrorIs(t, err, strconv.ErrSyntax)
}

func TestNewScorerExcludesConfiguredAccounts(t *testing.T) {
	scorer, err := NewScorer(ScoringConfig{V1: ScoringModeOn, ExcludedAccountIDs: "1, " + strconv.FormatUint(botID, 10)}, newMemoryReviewStore(nil))
	require.NoError(t, err)
	require.Equal(t, []Award{{UserID: "900", Points: reviewPoints}}, scoreAll(t, scorer, mergedByOther(botID)))
}

func TestShadowScorerCountsWithoutChangingAwards(t *testing.T) {
	legacyAward := []Award{{UserID: "7", Points: 2}}
	tests := []struct {
		name            string
		v1              Scorer
		wantDifferences int64
		wantErrors      int64
	}{
		{name: "same points", v1: fixedScorer{awards: []Award{{UserID: "7", Points: 1}, {UserID: "7", Points: 1}}}},
		{name: "two users differ", v1: fixedScorer{awards: []Award{{UserID: "8", Points: 2}}}, wantDifferences: 2},
		{name: "v1 fails", v1: fixedScorer{err: errStoreDown}, wantErrors: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
			scorer, err := newShadowScorer(fixedScorer{awards: legacyAward}, tt.v1, meter)
			require.NoError(t, err)

			require.Equal(t, legacyAward, scoreAll(t, scorer, mergedByOther(authorID)))
			require.Equal(t, tt.wantDifferences, counterValue(t, reader, shadowDifferencesMetric))
			require.Equal(t, tt.wantErrors, counterValue(t, reader, shadowErrorsMetric))
		})
	}
}

func TestShadowScorerReturnsLegacyError(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	scorer, err := newShadowScorer(fixedScorer{err: errStoreDown}, fixedScorer{}, meter)
	require.NoError(t, err)

	_, err = scorer.Score(context.Background(), mergedByOther(authorID))
	require.ErrorIs(t, err, errStoreDown)
}

func TestAwardDifferences(t *testing.T) {
	legacy := []Award{{UserID: "1", Points: 2}, {UserID: "2", Points: 5}, {UserID: "3", Points: 4}}
	v1 := []Award{{UserID: "4", Points: 3}, {UserID: "2", Points: 10}, {UserID: "3", Points: 1}, {UserID: "3", Points: 3}}

	require.Equal(t, []awardDifference{
		{userID: "1", legacy: 2, v1: 0},
		{userID: "2", legacy: 5, v1: 10},
		{userID: "4", legacy: 0, v1: 3},
	}, awardDifferences(legacy, v1))
}

type fixedScorer struct {
	awards []Award
	err    error
}

func (s fixedScorer) Score(context.Context, *EventRequest) ([]Award, error) {
	return s.awards, s.err
}

func counterValue(t *testing.T, reader sdkmetric.Reader, name string) int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &data))
	var total int64
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			require.True(t, ok)
			for _, point := range sum.DataPoints {
				total += point.Value
			}
		}
	}
	return total
}
