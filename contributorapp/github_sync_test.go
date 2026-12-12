package contributorapp

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/topicsname"
	eventpb "github.com/gocasters/rankr/protobuf/golang/event/v1"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type recordingStore struct{ saved chan int64 }

func (recordingStore) HasGitHubProfile(context.Context, int64) (bool, error) { return false, nil }
func (s recordingStore) SaveGitHubProfile(_ context.Context, p contributor.GitHubProfile) error {
	s.saved <- p.ID
	return nil
}
func (recordingStore) StaleGitHubProfiles(context.Context, int64, time.Time) ([]int64, error) {
	return nil, nil
}

// The webhook service names the stream EVENTS_STREAM; rankr_raw_events is only
// its subject. The consumer must find the stream by subject.
func TestReadGitHubEventsFindsStreamBySubject(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a NATS server; contributorapp short tests use no network")
	}
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir()})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	require.True(t, srv.ReadyForConnections(5*time.Second))

	conn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	require.NoError(t, err)
	_, err = js.CreateStream(t.Context(), jetstream.StreamConfig{
		Name: "EVENTS_STREAM", Subjects: []string{topicsname.StreamNameRawEvents},
	})
	require.NoError(t, err)
	event, err := proto.Marshal(&eventpb.Event{
		Provider: eventpb.EventProvider_EVENT_PROVIDER_GITHUB,
		Payload:  &eventpb.Event_PushPayload{PushPayload: &eventpb.PushPayload{UserId: 42}},
	})
	require.NoError(t, err)
	_, err = js.Publish(t.Context(), topicsname.StreamNameRawEvents, event)
	require.NoError(t, err)

	store := recordingStore{saved: make(chan int64, 1)}
	sync := contributor.GitHubSync{Store: store, Fetch: func(_ context.Context, id int64) (contributor.GitHubProfile, error) {
		return contributor.GitHubProfile{ID: id, Username: "octocat"}, nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errs := make(chan error, 1)
	go func() {
		errs <- readGitHubEvents(ctx, srv.ClientURL(), sync, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()

	select {
	case id := <-store.saved:
		require.Equal(t, int64(42), id)
	case err := <-errs:
		t.Fatalf("consumer stopped: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("event was not consumed")
	}
}
