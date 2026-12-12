package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gocasters/rankr/pkg/topicsname"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

func TestExternalProbeAndTelegramTopic(t *testing.T) {
	notification := make(chan [3]string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/github-webhook/health-check":
			w.WriteHeader(http.StatusBadGateway)
		case "/v1/leaderboard/public/42":
			if r.URL.Query().Get("page_size") == "1" {
				_, _ = w.Write([]byte(`{"rows":[]}`))
			}
		case "/send":
			notification <- [3]string{r.FormValue("chat_id"), r.FormValue("message_thread_id"), r.FormValue("text")}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.Timeout = probeTimeout
	findings := httpFindings(client, "external", srv.URL, 42)
	require.Equal(t, []string{"Health /github-webhook/health-check: HTTP 502"}, findings)
	require.NoError(t, notify(client, srv.URL+"/send", "-100123", 5, findings[0]))
	require.Equal(t, [3]string{"-100123", "5", findings[0]}, <-notification)
}

func TestNATSReportsOutstandingMessagesAndCountsOnlyDLQSubject(t *testing.T) {
	srv, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	require.True(t, srv.ReadyForConnections(5*time.Second))
	conn, err := nats.Connect(srv.ClientURL(), nats.Timeout(probeTimeout))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	require.NoError(t, err)
	processed := topicsname.TopicProcessedScoreEvents
	dlq := topicsname.TopicProcessedScoreEventsDLQ
	stream, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
		Name: topicsname.StreamNameLeaderboardscoringProcessedEvents, Subjects: []string{processed, dlq},
	})
	require.NoError(t, err)
	_, err = stream.CreateOrUpdateConsumer(t.Context(), jetstream.ConsumerConfig{
		Durable: "batch-processor", FilterSubject: processed, AckPolicy: jetstream.AckExplicitPolicy,
	})
	require.NoError(t, err)
	for _, subject := range []string{processed, processed, dlq} {
		_, err := js.Publish(t.Context(), subject, []byte("test"))
		require.NoError(t, err)
	}
	require.Equal(t, []string{
		"NATS consumer lag: batch-processor has 2 outstanding (limit 1)",
		"NATS DLQ size: 1 processed score events",
	}, natsFindings(t.Context(), srv.ClientURL(), "", 1))
}

func TestNATSFindsRawConsumerByStreamSubject(t *testing.T) {
	srv, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	require.True(t, srv.ReadyForConnections(5*time.Second))
	conn, err := nats.Connect(srv.ClientURL(), nats.Timeout(probeTimeout))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	require.NoError(t, err)
	processed, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
		Name:     topicsname.StreamNameLeaderboardscoringProcessedEvents,
		Subjects: []string{topicsname.TopicProcessedScoreEvents, topicsname.TopicProcessedScoreEventsDLQ},
	})
	require.NoError(t, err)
	_, err = processed.CreateOrUpdateConsumer(t.Context(), jetstream.ConsumerConfig{
		Durable: "batch-processor", AckPolicy: jetstream.AckExplicitPolicy,
		FilterSubject: topicsname.TopicProcessedScoreEvents,
	})
	require.NoError(t, err)
	// The webhook service names the stream EVENTS_STREAM; rankr_raw_events is its subject.
	raw, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
		Name: "EVENTS_STREAM", Subjects: []string{topicsname.StreamNameRawEvents},
	})
	require.NoError(t, err)
	_, err = raw.CreateOrUpdateConsumer(t.Context(), jetstream.ConsumerConfig{
		Durable: "scoring", AckPolicy: jetstream.AckExplicitPolicy,
	})
	require.NoError(t, err)
	for range 2 {
		_, err := js.Publish(t.Context(), topicsname.StreamNameRawEvents, []byte("test"))
		require.NoError(t, err)
	}
	require.Equal(t, []string{
		"NATS consumer lag: scoring has 2 outstanding (limit 1)",
	}, natsFindings(t.Context(), srv.ClientURL(), "scoring", 1))
}
