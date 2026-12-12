package nats

import (
	"context"
	"errors"
	"fmt"
	"time"

	natsgo "github.com/nats-io/nats.go"
)

// bindDurableConsumer owns the consumer separately from the Watermill subscription.
// A consumer created by Subscribe is deleted by nats.go when Watermill unsubscribes.
func bindDurableConsumer(ctx context.Context, conn *natsgo.Conn, cfg Config) (natsgo.SubOpt, string, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()

	js, err := conn.JetStream()
	if err != nil {
		return nil, "", err
	}
	opts := natsgo.Context(ctx)
	stream, err := js.StreamNameBySubject(cfg.DurableSubject, opts)
	if err != nil {
		return nil, "", fmt.Errorf("find stream for %q: %w", cfg.DurableSubject, err)
	}
	info, err := js.ConsumerInfo(stream, cfg.DurableName, opts)
	if errors.Is(err, natsgo.ErrConsumerNotFound) {
		consumer := natsgo.ConsumerConfig{
			Durable:        cfg.DurableName,
			FilterSubject:  cfg.DurableSubject,
			DeliverSubject: "_RANKR.DELIVER." + stream + "." + cfg.DurableName,
			DeliverGroup:   cfg.QueueGroup,
			AckPolicy:      natsgo.AckExplicitPolicy,
			AckWait:        cfg.AckWaitTimeout,
			MaxAckPending:  cfg.MaxInflight,
			// Unlimited: a transient failure such as a Redis outage must not drop
			// an event for good. Config is only applied on creation.
			MaxDeliver: -1,
		}
		// Initial delivery options govern creation only. The existing ack
		// floor remains authoritative on every later start.
		switch cfg.DeliverPolicy {
		case "", "new":
			consumer.DeliverPolicy = natsgo.DeliverNewPolicy
		case "all":
			consumer.DeliverPolicy = natsgo.DeliverAllPolicy
		case "by_start_time":
			start, parseErr := time.Parse(time.RFC3339, cfg.DeliverStartTime)
			if parseErr != nil {
				return nil, "", fmt.Errorf("deliver_start_time must be RFC3339 for by_start_time: %w", parseErr)
			}
			consumer.DeliverPolicy = natsgo.DeliverByStartTimePolicy
			consumer.OptStartTime = &start
		default:
			return nil, "", fmt.Errorf("invalid deliver_policy %q", cfg.DeliverPolicy)
		}

		info, err = js.AddConsumer(stream, &consumer, opts)
		if errors.Is(err, natsgo.ErrConsumerNameAlreadyInUse) {
			info, err = js.ConsumerInfo(stream, cfg.DurableName, opts)
		}
	}
	if err != nil {
		return nil, "", fmt.Errorf("provision consumer %q on %q: %w", cfg.DurableName, stream, err)
	}
	if info.Config.DeliverSubject == "" || info.Config.FilterSubject != cfg.DurableSubject ||
		info.Config.AckPolicy != natsgo.AckExplicitPolicy {
		return nil, "", fmt.Errorf("consumer %q on %q is not a push consumer with explicit ACKs for %q",
			cfg.DurableName, stream, cfg.DurableSubject)
	}
	return natsgo.Bind(stream, cfg.DurableName), info.Config.DeliverGroup, nil
}
