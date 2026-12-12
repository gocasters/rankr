package nats

import (
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestDurableConsumerRetainsAckFloorAcrossShutdown(t *testing.T) {
	for _, stream := range []string{"EVENTS_STREAM", "rankr_raw_events"} {
		t.Run(stream, func(t *testing.T) {
			t.Parallel()
			testDurableShutdown(t, stream)
		})
	}
}

func testDurableShutdown(t *testing.T, stream string) {
	t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	require.True(t, srv.ReadyForConnections(5*time.Second))

	conn, err := natsgo.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := conn.JetStream()
	require.NoError(t, err)

	const subject = "rankr_raw_events"
	_, err = js.AddStream(&natsgo.StreamConfig{
		Name: stream, Subjects: []string{subject}, MaxBytes: 256 << 10, Storage: natsgo.FileStorage,
	})
	require.NoError(t, err)
	_, err = js.Publish(subject, []byte("historical"))
	require.NoError(t, err)

	cfg := validConfig
	cfg.URL = srv.ClientURL()
	cfg.UseJetStream = true
	cfg.DurableSubject = subject
	cfg.AckWaitTimeout = time.Second
	cfg.DeliverPolicy = "new"
	if stream != subject {
		historical, err := js.GetMsg(stream, 1)
		require.NoError(t, err)
		cfg.DeliverPolicy = "by_start_time"
		cfg.DeliverStartTime = historical.Time.Add(time.Nanosecond).Format(time.RFC3339Nano)
	}

	run := func(payload string, publish bool, sequence uint64, redeliver bool) *natsgo.ConsumerInfo {
		t.Helper()
		adapter, err := New(t.Context(), cfg, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = adapter.Close() })
		messages, err := adapter.Subscriber().Subscribe(t.Context(), subject)
		require.NoError(t, err)
		if publish {
			_, err := js.Publish(subject, []byte(payload))
			require.NoError(t, err)
		}

		msg := receiveRawEvent(t, messages, payload)
		if redeliver {
			msg = receiveRawEvent(t, messages, payload)
		}
		require.True(t, msg.Ack())
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(stream, cfg.DurableName)
			return err == nil && info.AckFloor.Stream == sequence && info.NumAckPending == 0
		}, 3*time.Second, 10*time.Millisecond)
		require.NoError(t, adapter.Close())
		info, err := js.ConsumerInfo(stream, cfg.DurableName)
		require.NoError(t, err, "graceful shutdown must preserve the durable")
		return info
	}

	first := run("first event", true, 2, false)
	require.Equal(t, uint64(2), first.AckFloor.Stream)
	// A transient failure (e.g. Redis down) must never drop an event for good.
	require.Equal(t, -1, first.Config.MaxDeliver, "durable consumer must redeliver without limit")
	_, err = js.Publish(subject, []byte("event during downtime"))
	require.NoError(t, err)
	cfg.DeliverPolicy = "all"
	second := run("event during downtime", false, 3, false)
	require.Equal(t, first.Created, second.Created)
	require.Equal(t, first.Config.DeliverPolicy, second.Config.DeliverPolicy)
	require.Equal(t, uint64(3), second.AckFloor.Stream)
	if stream != subject {
		// The subscriber times out before the broker ACK deadline. Returning
		// from the handler without an ACK must leave the message pending.
		cfg.AckWaitTimeout = 250 * time.Millisecond
		run("unacknowledged event", true, 4, true)
	}

	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	require.EqualValues(t, 256<<10, info.Config.MaxBytes)
	require.Equal(t, natsgo.FileStorage, info.Config.Storage)
}

func receiveRawEvent(t *testing.T, messages <-chan *message.Message, payload string) *message.Message {
	t.Helper()
	select {
	case msg := <-messages:
		require.NotNil(t, msg)
		require.Equal(t, payload, string(msg.Payload))
		return msg
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", payload)
		return nil
	}
}

// use_jetstream: false must mean core NATS. Watermill enables JetStream unless
// told otherwise, which created an ephemeral DeliverAll consumer that replayed
// the whole raw-events stream on every restart (stage scored history 9 times).
func TestCoreNATSDoesNotCreateJetStreamConsumer(t *testing.T) {
	srv, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	require.True(t, srv.ReadyForConnections(5*time.Second))

	conn, err := natsgo.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := conn.JetStream()
	require.NoError(t, err)
	const subject = "rankr_raw_events"
	_, err = js.AddStream(&natsgo.StreamConfig{Name: "EVENTS_STREAM", Subjects: []string{subject}})
	require.NoError(t, err)
	_, err = js.Publish(subject, []byte("historical"))
	require.NoError(t, err)

	cfg := validConfig
	cfg.URL = srv.ClientURL()
	cfg.UseJetStream = false
	adapter, err := New(t.Context(), cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = adapter.Close() })
	messages, err := adapter.Subscriber().Subscribe(t.Context(), subject)
	require.NoError(t, err)

	info, err := js.StreamInfo("EVENTS_STREAM")
	require.NoError(t, err)
	require.Zero(t, info.State.Consumers, "core NATS must not create a JetStream consumer")
	select {
	case msg := <-messages:
		t.Fatalf("history replayed: %q", msg.Payload)
	case <-time.After(300 * time.Millisecond):
	}
}
