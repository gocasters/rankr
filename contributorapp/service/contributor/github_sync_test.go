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
}

func (s syncStore) HasGitHubProfile(_ context.Context, id int64) (bool, error) {
	_, ok := s.profiles[id]
	return ok, nil
}

func (s syncStore) SaveGitHubProfile(_ context.Context, profile GitHubProfile) error {
	s.profiles[profile.ID] = profile
	return nil
}

func TestSyncGitHubEventReplay(t *testing.T) {
	store := syncStore{profiles: map[int64]GitHubProfile{}}
	var calls []int64
	sync := NewGitHubSync(store, func(_ context.Context, id int64) (GitHubProfile, error) {
		calls = append(calls, id)
		return GitHubProfile{ID: id, Username: "octocat"}, nil
	})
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
}

type takenStore struct{ syncStore }

func (takenStore) SaveGitHubProfile(context.Context, GitHubProfile) error {
	return ErrGitHubUsernameTaken
}

func pushEvent(t *testing.T, userID uint64) []byte {
	t.Helper()
	event, err := proto.Marshal(&eventpb.Event{
		Provider: eventpb.EventProvider_EVENT_PROVIDER_GITHUB,
		Payload:  &eventpb.Event_PushPayload{PushPayload: &eventpb.PushPayload{UserId: userID}},
	})
	require.NoError(t, err)
	return event
}

// A username held by another row, or a deleted GitHub account, is a permanent
// failure: the event is skipped, and later events for the same account do not
// call the GitHub API again until the skip expires.
func TestSyncSkipsPermanentFailuresWithoutRefetch(t *testing.T) {
	for name, tc := range map[string]struct {
		store GitHubSyncStore
		fetch func(context.Context, int64) (GitHubProfile, error)
	}{
		"username taken": {
			store: takenStore{syncStore{profiles: map[int64]GitHubProfile{}}},
			fetch: func(_ context.Context, id int64) (GitHubProfile, error) {
				return GitHubProfile{ID: id, Username: "admin"}, nil
			},
		},
		"account missing": {
			store: syncStore{profiles: map[int64]GitHubProfile{}},
			fetch: func(context.Context, int64) (GitHubProfile, error) {
				return GitHubProfile{}, errGitHubAccountMissing
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			now := time.Unix(1_800_000_000, 0)
			sync := NewGitHubSync(tc.store, func(ctx context.Context, id int64) (GitHubProfile, error) {
				calls++
				return tc.fetch(ctx, id)
			})
			sync.now = func() time.Time { return now }

			require.NoError(t, sync.ProcessEvent(t.Context(), pushEvent(t, 7)))
			require.NoError(t, sync.ProcessEvent(t.Context(), pushEvent(t, 7)))
			require.Equal(t, 1, calls)

			now = now.Add(skipFor + time.Second)
			require.NoError(t, sync.ProcessEvent(t.Context(), pushEvent(t, 7)))
			require.Equal(t, 2, calls)
		})
	}
}

// A temporary failure is returned so the message is redelivered, and is not
// remembered as a skip.
func TestSyncReturnsTemporaryFailure(t *testing.T) {
	calls := 0
	sync := NewGitHubSync(syncStore{profiles: map[int64]GitHubProfile{}}, func(context.Context, int64) (GitHubProfile, error) {
		calls++
		return GitHubProfile{}, errors.New("temporary GitHub failure")
	})
	require.ErrorContains(t, sync.ProcessEvent(t.Context(), pushEvent(t, 7)), "temporary GitHub failure")
	require.Error(t, sync.ProcessEvent(t.Context(), pushEvent(t, 7)))
	require.Equal(t, 2, calls)
}
