package contributor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	eventpb "github.com/gocasters/rankr/protobuf/golang/event/v1"
	"google.golang.org/protobuf/proto"
)

type GitHubProfile struct {
	ID       int64  `json:"id"`
	Username string `json:"login"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar_url"`
}

type GitHubSyncStore interface {
	HasGitHubProfile(context.Context, int64) (bool, error)
	SaveGitHubProfile(context.Context, GitHubProfile) error
	StaleGitHubProfiles(context.Context, int64, time.Time) ([]int64, error)
}

type GitHubSync struct {
	Store GitHubSyncStore
	Fetch func(context.Context, int64) (GitHubProfile, error)
}

var errGitHubAccountMissing = errors.New("GitHub account unavailable")

// ErrGitHubUsernameTaken means another contributor row holds the username.
// Accounts are never linked by username, so the profile is left unsynced.
var ErrGitHubUsernameTaken = errors.New("GitHub username held by another contributor")

func NewGitHubFetcher(token string) func(context.Context, int64) (GitHubProfile, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context, id int64) (GitHubProfile, error) {
		var profile GitHubProfile
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/"+strconv.FormatInt(id, 10), nil)
		if err != nil {
			return profile, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return profile, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return profile, errGitHubAccountMissing
		}
		if resp.StatusCode != http.StatusOK {
			return profile, fmt.Errorf("GitHub profile lookup: HTTP %d", resp.StatusCode)
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&profile); err != nil {
			return profile, err
		}
		if profile.ID != id || profile.Username == "" {
			return profile, fmt.Errorf("invalid GitHub profile for account %d", id)
		}
		return profile, nil
	}
}

func (s GitHubSync) ProcessEvent(ctx context.Context, data []byte) error {
	var event eventpb.Event
	if proto.Unmarshal(data, &event) != nil || event.GetProvider() != eventpb.EventProvider_EVENT_PROVIDER_GITHUB {
		return nil
	}
	var ids []uint64
	switch p := event.GetPayload().(type) {
	case *eventpb.Event_PrOpenedPayload:
		ids = []uint64{p.PrOpenedPayload.GetUserId()}
	case *eventpb.Event_PrClosedPayload:
		ids = []uint64{p.PrClosedPayload.GetUserId(), p.PrClosedPayload.GetMergerUserId()}
	case *eventpb.Event_PrReviewPayload:
		ids = []uint64{p.PrReviewPayload.GetReviewerUserId()}
	case *eventpb.Event_IssueOpenedPayload:
		ids = []uint64{p.IssueOpenedPayload.GetUserId()}
	case *eventpb.Event_IssueClosedPayload:
		ids = []uint64{p.IssueClosedPayload.GetUserId()}
	case *eventpb.Event_IssueCommentedPayload:
		ids = []uint64{p.IssueCommentedPayload.GetUserId()}
	case *eventpb.Event_PushPayload:
		ids = []uint64{p.PushPayload.GetUserId()}
	}
	for _, id := range ids {
		if id == 0 || id > math.MaxInt64 {
			continue
		}
		found, err := s.Store.HasGitHubProfile(ctx, int64(id))
		if err != nil {
			return fmt.Errorf("check GitHub account %d: %w", id, err)
		}
		if !found {
			if err := s.sync(ctx, int64(id)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s GitHubSync) Refresh(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-7 * 24 * time.Hour)
	var after int64
	var firstFailure error
	for ctx.Err() == nil {
		ids, err := s.Store.StaleGitHubProfiles(ctx, after, cutoff)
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
			if err := s.sync(ctx, id); err != nil && firstFailure == nil {
				firstFailure = err
			}
			after = id
		}
	}
	return firstFailure
}

func (s GitHubSync) sync(ctx context.Context, id int64) error {
	profile, err := s.Fetch(ctx, id)
	if errors.Is(err, errGitHubAccountMissing) {
		return nil
	}
	if err == nil {
		err = s.Store.SaveGitHubProfile(ctx, profile)
		if errors.Is(err, ErrGitHubUsernameTaken) {
			return nil // permanent; redelivery cannot resolve it
		}
	}
	if err != nil {
		return fmt.Errorf("sync GitHub account %d: %w", id, err)
	}
	return nil
}
