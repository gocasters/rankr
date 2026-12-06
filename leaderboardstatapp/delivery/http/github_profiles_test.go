package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gocasters/rankr/leaderboardstatapp/service/leaderboardstat"
	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/gocasters/rankr/pkg/logger"
	pb "github.com/gocasters/rankr/protobuf/golang/contributor/v1"
	types "github.com/gocasters/rankr/type"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

type profileLookup struct {
	got []int64
	err error
}

func (l *profileLookup) BatchGetGitHubProfiles(_ context.Context, ids []int64) ([]*pb.GitHubProfile, error) {
	l.got = ids
	return []*pb.GitHubProfile{
		{GithubId: 1, PrivacyMode: "real", GithubUsername: "public-user", DisplayName: "Public Name", AvatarUrl: "https://example.com/avatar"},
		{GithubId: 2, PrivacyMode: "anonymous", GithubUsername: "private-user", DisplayName: "Private Name", AvatarUrl: "https://example.com/private"},
	}, l.err
}

func TestPublicProfilesKeepScoresAndMaskPrivateAndMissingProfiles(t *testing.T) {
	lookup := &profileLookup{}
	first, second, third := uint64(1), uint64(2), uint64(3)
	h := Handler{githubProfiles: lookup, pseudonymKey: []byte("synthetic-key-for-a-unit-test-only")}
	rows := []PublicLeaderboardRowResponse{{UserID: &first, Rank: 1, Score: 8}, {UserID: &second, Rank: 2, Score: 7}, {UserID: &third, Rank: 3, Score: 5}}
	h.enrichRows(t.Context(), 42, rows)
	require.Equal(t, []int64{1, 2, 3}, lookup.got)
	require.Equal(t, "public-user", rows[0].GitHubUsername)
	require.Equal(t, "Public Name", rows[0].DisplayName)
	require.Equal(t, "https://example.com/avatar", rows[0].AvatarURL)
	for _, row := range rows[1:] {
		require.Nil(t, row.UserID)
		require.Empty(t, row.GitHubUsername)
		require.Empty(t, row.AvatarURL)
		require.Contains(t, row.DisplayName, "Contributor ")
	}
	require.Equal(t, float64(7), rows[1].Score)
	require.NotEqual(t, rows[1].DisplayName, rows[2].DisplayName)
	replay := []PublicLeaderboardRowResponse{{UserID: &second}}
	h.enrichRows(t.Context(), 42, replay)
	require.Equal(t, rows[1].DisplayName, replay[0].DisplayName)
	data, err := json.Marshal(rows[1])
	require.NoError(t, err)
	require.NotContains(t, string(data), "user_id")
	require.NotContains(t, string(data), "Private Name")

	lookup.err = errors.New("contributor unavailable")
	outage := []PublicLeaderboardRowResponse{{UserID: &first, Rank: 1, Score: 8}}
	h.enrichRows(t.Context(), 42, outage)
	require.Nil(t, outage[0].UserID)
	require.Equal(t, float64(8), outage[0].Score)
}

type profileTestLeaderboard struct{}

func (profileTestLeaderboard) GetPublicLeaderboardPaginated(context.Context, types.ID, int32, int32) ([]leaderboardstat.UserScoreEntry, int64, error) {
	return []leaderboardstat.UserScoreEntry{{UserID: 1, Score: 10}, {UserID: 2, Score: 8}}, 2, nil
}

func (profileTestLeaderboard) SetPublicLeaderboard(context.Context, types.ID, string, map[int]float64, time.Duration) error {
	return nil
}

func TestPublicLeaderboardRouteProfilesFlag(t *testing.T) {
	require.NoError(t, logger.Init(logger.Config{Level: "error"}))
	for _, test := range []struct {
		name   string
		key    string
		wantID bool
	}{
		{name: "legacy", wantID: true},
		{name: "enriched", key: "synthetic-key-for-a-unit-test-only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc := leaderboardstat.NewService(nil, leaderboardstat.Validator{}, cachemanager.CacheManager{}, profileTestLeaderboard{}, nil, nil, nil)
			handler := NewHandler(svc, &profileLookup{}, test.key)
			e := echo.New()
			e.GET("/v1/leaderboard/public/:project_id", handler.GetPublicLeaderboard)
			response := httptest.NewRecorder()
			e.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/leaderboard/public/42", nil))
			require.Equal(t, http.StatusOK, response.Code)
			var result GetPublicLeaderboardResponse
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
			require.Len(t, result.Rows, 2)
			require.Equal(t, float64(8), result.Rows[1].Score)
			if test.wantID {
				require.Equal(t, uint64(2), *result.Rows[1].UserID)
				require.Empty(t, result.Rows[0].GitHubUsername)
			} else {
				require.Nil(t, result.Rows[1].UserID)
				require.Equal(t, "public-user", result.Rows[0].GitHubUsername)
			}
		})
	}
}
