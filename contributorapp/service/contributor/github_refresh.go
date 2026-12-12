package contributor

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// GitHubRefreshStore lists profiles not refreshed since a cutoff and marks a
// profile as checked without changing it.
type GitHubRefreshStore interface {
	GitHubSyncStore
	StaleGitHubProfiles(ctx context.Context, after int64, cutoff time.Time) ([]int64, error)
	TouchGitHubProfile(ctx context.Context, id int64) error
}

// Refresh refetches every profile last updated more than 7 days before now.
// A rate-limit response ends the pass; an account gone from GitHub is marked
// checked; other failures are reported after the pass.
func (s *GitHubSync) Refresh(ctx context.Context, store GitHubRefreshStore, now time.Time) error {
	cutoff := now.Add(-7 * 24 * time.Hour)
	var after int64
	var firstFailure error
	for ctx.Err() == nil {
		ids, err := store.StaleGitHubProfiles(ctx, after, cutoff)
		if err != nil {
			return fmt.Errorf("list stale GitHub profiles: %w", err)
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			after = id
			profile, err := s.fetch(ctx, id)
			switch {
			case errors.Is(err, ErrGitHubRateLimited):
				return fmt.Errorf("refresh GitHub account %d: %w", id, err)
			case errors.Is(err, errGitHubAccountMissing):
				err = store.TouchGitHubProfile(ctx, id)
			case err == nil:
				err = store.SaveGitHubProfile(ctx, profile)
				if errors.Is(err, ErrGitHubUsernameTaken) {
					err = store.TouchGitHubProfile(ctx, id) // permanent; check again next week
				}
			}
			if err != nil && firstFailure == nil {
				firstFailure = fmt.Errorf("refresh GitHub account %d: %w", id, err)
			}
		}
	}
	return firstFailure
}
