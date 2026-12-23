package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gocasters/rankr/adapter/project"
	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/stretchr/testify/require"
)

type recentStub struct {
	LeaderboardScoring
	called int64
}

func (s *recentStub) RecentScores(_ context.Context, repoID int64) ([]leaderboardscoring.RecentScore, error) {
	s.called = repoID
	return []leaderboardscoring.RecentScore{{EventType: "issue_opened", Score: 3, Timestamp: time.Unix(0, 0).UTC()}}, nil
}

func TestRecentProjectScoresDisabledByDefault(t *testing.T) {
	const route = "/v1/projects/:id/recent-scores"
	srv, err := httpserver.New(httpserver.Config{Port: 8082, PublicPaths: []string{route}})
	require.NoError(t, err)
	New(srv, NewHandler(&recentStub{})).RegisterRoutes()
	for _, r := range srv.GetRouter().Routes() {
		require.NotEqual(t, route, r.Path)
	}
}

func TestRecentProjectScores(t *testing.T) {
	const id = "9a0a1c5c-38c2-4717-b250-54515830b35f"
	for _, tt := range []struct {
		name, id, repo   string
		upstream, status int
		wantRepo         int64
	}{
		{"public", id, "5001", 200, 200, 5001},
		{"invalid", "bad", "", 0, 400, 0},
		{"private", id, "", 404, 404, 0},
		{"unavailable", id, "", 500, 502, 0},
		{"another project claims same repo", "9a0a1c5c-38c2-4717-b250-54515830b35e", "5001", 200, 404, 0},
		{"approved project relinked", id, "5002", 200, 404, 0},
		{"leading zero", id, "05001", 200, 502, 0},
		{"explicit sign", id, "+5001", 200, 502, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/projects/public/"+tt.id || tt.upstream == 0 {
					t.Errorf("unexpected lookup %s", r.URL)
					return
				}
				w.WriteHeader(tt.upstream)
				_, _ = fmt.Fprintf(w, `{"repository_id":%q,"provider":"GITHUB"}`, tt.repo)
			}))
			defer api.Close()
			svc := &recentStub{}
			h := NewHandler(svc)
			projects, err := project.NewHTTPClient(api.URL, time.Second)
			require.NoError(t, err)
			h.Projects = projects
			h.PublicScoreRepos = map[string]int64{id: 5001}
			srv, err := httpserver.New(httpserver.Config{Port: 8082, PublicPaths: []string{"/v1/projects/:id/recent-scores"}})
			require.NoError(t, err)
			New(srv, h).RegisterRoutes()
			rec := httptest.NewRecorder()
			srv.GetRouter().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/projects/"+tt.id+"/recent-scores", nil))
			require.Equal(t, tt.status, rec.Code)
			require.Equal(t, tt.wantRepo, svc.called)
			if tt.status == 200 {
				require.JSONEq(t, `{"repository_id":"5001","events":[{"event_type":"issue_opened","score":3,"timestamp":"1970-01-01T00:00:00Z"}]}`, rec.Body.String())
			}
		})
	}
}
