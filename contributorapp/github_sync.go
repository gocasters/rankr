package contributorapp

import (
	"context"
	"log/slog"
	"time"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/topicsname"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type GitHubSyncConfig struct {
	Enabled bool   `koanf:"enabled"`
	NATSURL string `koanf:"nats_url"`
	Token   string `koanf:"token"`
}

// refreshGitHubProfiles refetches profiles older than 7 days, at start and
// then hourly. Run it on one replica only: passes are not coordinated.
func refreshGitHubProfiles(ctx context.Context, sync *contributor.GitHubSync, store contributor.GitHubRefreshStore, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := sync.Refresh(ctx, store, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("GitHub profile refresh failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func consumeGitHubEvents(ctx context.Context, addr string, sync *contributor.GitHubSync, log *slog.Logger) {
	retry := time.NewTicker(5 * time.Second)
	defer retry.Stop()
	for ctx.Err() == nil {
		if err := readGitHubEvents(ctx, addr, sync, log); err != nil && ctx.Err() == nil {
			log.Warn("GitHub event subscription unavailable", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
		}
	}
}

func readGitHubEvents(ctx context.Context, addr string, sync *contributor.GitHubSync, log *slog.Logger) error {
	conn, err := nats.Connect(addr, nats.Timeout(5*time.Second))
	if err != nil {
		return err
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		return err
	}
	// rankr_raw_events is the subject; the stream name (EVENTS_STREAM) comes from webhook config.
	stream, err := js.StreamNameBySubject(ctx, topicsname.StreamNameRawEvents)
	if err != nil {
		return err
	}
	consumer, err := js.CreateOrUpdateConsumer(ctx, stream, jetstream.ConsumerConfig{
		Durable: "contributor-github-sync", FilterSubject: topicsname.StreamNameRawEvents,
		AckPolicy: jetstream.AckExplicitPolicy, AckWait: 30 * time.Second, MaxAckPending: 32,
	})
	if err != nil {
		return err
	}

	for ctx.Err() == nil {
		batch, err := consumer.Fetch(1, jetstream.FetchMaxWait(3*time.Second))
		if err != nil {
			return err
		}
		for msg := range batch.Messages() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := sync.ProcessEvent(ctx, msg.Data()); err != nil {
				log.Warn("GitHub event sync failed", "error", err)
				if err := msg.NakWithDelay(time.Minute); err != nil {
					log.Warn("GitHub event negative acknowledgement failed", "error", err)
				}
			} else if err := msg.Ack(); err != nil {
				log.Warn("GitHub event acknowledgement failed", "error", err)
			}
		}
		if err := batch.Error(); err != nil {
			return err
		}
	}
	return ctx.Err()
}
