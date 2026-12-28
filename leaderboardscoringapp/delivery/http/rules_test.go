package http

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	scoring "github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/stretchr/testify/require"
)

func TestActiveRules(t *testing.T) {
	const path = "/v1/scoring/rules"
	get := func(engine scoring.Scorer) *httptest.ResponseRecorder {
		srv, err := httpserver.New(httpserver.Config{Port: 8081, PublicPaths: []string{path}})
		require.NoError(t, err)
		svc := scoring.NewService(nil, nil, nil, "", scoring.NewValidator(), engine)
		New(srv, NewHandler(svc)).RegisterRoutes()
		rec := httptest.NewRecorder()
		srv.GetRouter().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	legacy := scoring.NewLegacyScorer()
	res := get(legacy)
	require.Equal(t, 200, res.Code)
	var data struct {
		Version string
		Rules   []struct {
			Event  string
			Points int64
		}
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &data))
	require.Equal(t, "legacy", data.Version)
	require.Len(t, data.Rules, 7)
	seen := map[string]bool{}
	for _, rule := range data.Rules {
		require.False(t, seen[rule.Event])
		seen[rule.Event] = true
		awards, err := legacy.Score(t.Context(), &scoring.EventRequest{EventName: rule.Event, UserID: "8"})
		require.NoError(t, err)
		require.Equal(t, []scoring.Award{{UserID: "8", Points: rule.Points}}, awards)
	}
	v1 := get(scoring.NewRulesV1Scorer(nil, []uint64{123456789}))
	require.Equal(t, 200, v1.Code)
	require.JSONEq(t, `{"version":"v1","daily_review_cap":5,"rules":[{"event":"merged_pull_request","points":10},{"event":"merged_review","points":3}]}`, v1.Body.String())
	require.Equal(t, 503, get(nil).Code)
}
