package contributor

import (
	"context"
	"errors"
	"testing"
	"time"

	eventpb "github.com/gocasters/rankr/protobuf/golang/event/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type syncStore struct {
	profiles map[int64]GitHubProfile
	stale    []int64
}

func (s syncStore) HasGitHubProfile(_ context.Context, id int64) (bool, error) {
	_, ok := s.profiles[id]
	return ok, nil
}

func (s syncStore) SaveGitHubProfile(_ context.Context, profile GitHubProfile) error {
	s.profiles[profile.ID] = profile
	return nil
}

func (s syncStore) StaleGitHubProfiles(_ context.Context, after int64, _ time.Time) ([]int64, error) {
	if after > 0 {
		return nil, nil
	}
	return s.stale, nil
}

func TestSyncGitHubEventReplayAndRefresh(t *testing.T) {
	store := syncStore{profiles: map[int64]GitHubProfile{}, stale: []int64{42, 73}}
	var calls []int64
	sync := GitHubSync{Store: store, Fetch: func(_ context.Context, id int64) (GitHubProfile, error) {
		calls = append(calls, id)
		if id == 73 {
			return GitHubProfile{}, errors.New("temporary GitHub failure")
		}
		return GitHubProfile{ID: id, Username: "octocat"}, nil
	}}
	event, err := proto.Marshal(&eventpb.Event{
		Provider: eventpb.EventProvider_EVENT_PROVIDER_GITHUB,
		Payload: &eventpb.Event_PrReviewPayload{
			PrReviewPayload: &eventpb.PullRequestReviewSubmittedPayload{ReviewerUserId: 42},
		},
	})
	require.NoError(t, err)
	require.NoError(t, sync.ProcessEvent(t.Context(), event))
	require.NoError(t, sync.ProcessEvent(t.Context(), event))
	require.Equal(t, []int64{42}, calls)
	require.Equal(t, "octocat", store.profiles[42].Username)

	require.ErrorContains(t, sync.Refresh(t.Context(), time.Now()), "temporary GitHub failure")
	require.Equal(t, []int64{42, 42, 73}, calls)
}

type takenStore struct{ syncStore }

func (takenStore) SaveGitHubProfile(context.Context, GitHubProfile) error {
	return ErrGitHubUsernameTaken
}

// A username held by another row is a permanent conflict: the event is
// skipped instead of being redelivered forever.
func TestSyncSkipsUsernameConflict(t *testing.T) {
	sync := GitHubSync{
		Store: takenStore{syncStore{profiles: map[int64]GitHubProfile{}}},
		Fetch: func(_ context.Context, id int64) (GitHubProfile, error) {
			return GitHubProfile{ID: id, Username: "admin"}, nil
		},
	}
	event, err := proto.Marshal(&eventpb.Event{
		Provider: eventpb.EventProvider_EVENT_PROVIDER_GITHUB,
		Payload:  &eventpb.Event_PushPayload{PushPayload: &eventpb.PushPayload{UserId: 7}},
	})
	require.NoError(t, err)
	require.NoError(t, sync.ProcessEvent(t.Context(), event))
}
