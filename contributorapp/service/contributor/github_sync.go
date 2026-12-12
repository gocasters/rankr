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
	"sync"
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
}

// skipFor is how long an account with a permanent failure (username held by
// another row, or deleted on GitHub) is skipped before it is fetched again.
const skipFor = 24 * time.Hour

type GitHubSync struct {
	store GitHubSyncStore
	fetch func(context.Context, int64) (GitHubProfile, error)
	now   func() time.Time

	mu      sync.Mutex
	skipped map[int64]time.Time // account ID -> skip until
}

func NewGitHubSync(store GitHubSyncStore, fetch func(context.Context, int64) (GitHubProfile, error)) *GitHubSync {
	return &GitHubSync{store: store, fetch: fetch, now: time.Now, skipped: map[int64]time.Time{}}
}

var errGitHubAccountMissing = errors.New("GitHub account unavailable")

// ErrGitHubUsernameTaken means another contributor row holds the username.
// Accounts are never linked by username, so the profile is left unsynced.
var ErrGitHubUsernameTaken = errors.New("GitHub username held by another contributor")

// ErrGitHubRateLimited means the GitHub API quota is used up (HTTP 429, or
// 403 with no requests remaining).
var ErrGitHubRateLimited = errors.New("GitHub API rate limit reached")

func NewGitHubFetcher(token string) func(context.Context, int64) (GitHubProfile, error) {
	return newGitHubFetcher(&http.Client{Timeout: 5 * time.Second}, "https://api.github.com", token)
}

func newGitHubFetcher(client *http.Client, baseURL, token string) func(context.Context, int64) (GitHubProfile, error) {
	return func(ctx context.Context, id int64) (GitHubProfile, error) {
		var profile GitHubProfile
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/user/"+strconv.FormatInt(id, 10), nil)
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
		if resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0") {
			return profile, ErrGitHubRateLimited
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

func (s *GitHubSync) ProcessEvent(ctx context.Context, data []byte) error {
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
		if id == 0 || id > math.MaxInt64 || s.isSkipped(int64(id)) {
			continue
		}
		found, err := s.store.HasGitHubProfile(ctx, int64(id))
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

func (s *GitHubSync) sync(ctx context.Context, id int64) error {
	profile, err := s.fetch(ctx, id)
	if err == nil {
		err = s.store.SaveGitHubProfile(ctx, profile)
	}
	if errors.Is(err, errGitHubAccountMissing) || errors.Is(err, ErrGitHubUsernameTaken) {
		s.skip(id) // permanent; redelivery cannot resolve it
		return nil
	}
	if err != nil {
		return fmt.Errorf("sync GitHub account %d: %w", id, err)
	}
	return nil
}

func (s *GitHubSync) isSkipped(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.skipped[id]
	if ok && !s.now().Before(until) {
		delete(s.skipped, id)
		return false
	}
	return ok
}

func (s *GitHubSync) skip(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if len(s.skipped) >= 1024 {
		for k, until := range s.skipped {
			if !now.Before(until) {
				delete(s.skipped, k)
			}
		}
	}
	s.skipped[id] = now.Add(skipFor)
}
