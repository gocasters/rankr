package contributor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type refreshStore struct {
	syncStore
	stale   []int64
	touched []int64
}

func (s *refreshStore) StaleGitHubProfiles(_ context.Context, after int64, _ time.Time) ([]int64, error) {
	var ids []int64
	for _, id := range s.stale {
		if id > after {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *refreshStore) TouchGitHubProfile(_ context.Context, id int64) error {
	s.touched = append(s.touched, id)
	return nil
}

// Stale profiles are refetched; a temporary failure does not stop the pass
// and is reported at the end.
func TestRefreshRefetchesStaleProfiles(t *testing.T) {
	store := &refreshStore{syncStore: syncStore{profiles: map[int64]GitHubProfile{}}, stale: []int64{42, 73, 99}}
	var calls []int64
	sync := NewGitHubSync(store, func(_ context.Context, id int64) (GitHubProfile, error) {
		calls = append(calls, id)
		if id == 73 {
			return GitHubProfile{}, errors.New("temporary GitHub failure")
		}
		return GitHubProfile{ID: id, Username: "octocat"}, nil
	})
	require.ErrorContains(t, sync.Refresh(t.Context(), store, time.Now()), "temporary GitHub failure")
	require.Equal(t, []int64{42, 73, 99}, calls)
	require.Contains(t, store.profiles, int64(99))
}

// A rate-limit response ends the pass at once instead of spending the rest
// of the quota on calls that will fail.
func TestRefreshStopsOnRateLimit(t *testing.T) {
	store := &refreshStore{syncStore: syncStore{profiles: map[int64]GitHubProfile{}}, stale: []int64{42, 73, 99}}
	var calls []int64
	sync := NewGitHubSync(store, func(_ context.Context, id int64) (GitHubProfile, error) {
		calls = append(calls, id)
		return GitHubProfile{}, ErrGitHubRateLimited
	})
	require.ErrorIs(t, sync.Refresh(t.Context(), store, time.Now()), ErrGitHubRateLimited)
	require.Equal(t, []int64{42}, calls)
}

// An account deleted on GitHub is marked as checked, so it is not refetched
// every hour.
func TestRefreshMarksMissingAccountChecked(t *testing.T) {
	store := &refreshStore{syncStore: syncStore{profiles: map[int64]GitHubProfile{}}, stale: []int64{42}}
	sync := NewGitHubSync(store, func(context.Context, int64) (GitHubProfile, error) {
		return GitHubProfile{}, errGitHubAccountMissing
	})
	require.NoError(t, sync.Refresh(t.Context(), store, time.Now()))
	require.Equal(t, []int64{42}, store.touched)
}

func TestFetcherReportsRateLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		remaining string
		want      error
	}{
		"429":                   {http.StatusTooManyRequests, "", ErrGitHubRateLimited},
		"403 quota exhausted":   {http.StatusForbidden, "0", ErrGitHubRateLimited},
		"403 other (not quota)": {http.StatusForbidden, "12", nil},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.remaining != "" {
					w.Header().Set("X-RateLimit-Remaining", tc.remaining)
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			_, err := newGitHubFetcher(srv.Client(), srv.URL, "")(t.Context(), 42)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			} else {
				require.NotErrorIs(t, err, ErrGitHubRateLimited)
			}
		})
	}
}
