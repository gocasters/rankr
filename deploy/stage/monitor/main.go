// Command monitor probes Rankr and reports failed checks to a Telegram topic.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gocasters/rankr/pkg/leaderboardcache"
	"github.com/gocasters/rankr/pkg/topicsname"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/redis/go-redis/v9"
)

const probeTimeout = 5 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 4 || (os.Args[1] != "internal" && os.Args[1] != "external") {
		return fmt.Errorf("usage: monitor internal|external BASE_URL PROJECT_ID")
	}
	mode, base := os.Args[1], strings.TrimRight(os.Args[2], "/")
	baseURL, err := url.Parse(base)
	if err != nil || baseURL.Host == "" || baseURL.User != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return fmt.Errorf("base URL must be an HTTP(S) URL without credentials, a query or a fragment")
	}
	projectID, err := strconv.ParseUint(os.Args[3], 10, 64)
	if err != nil || projectID == 0 {
		return fmt.Errorf("project ID must be a positive GitHub repository ID")
	}
	token, chat := os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID")
	thread, err := strconv.ParseUint(os.Getenv("TELEGRAM_THREAD_ID"), 10, 64)
	if token == "" || chat == "" || err != nil || thread == 0 {
		return fmt.Errorf("set TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID and TELEGRAM_THREAD_ID")
	}
	client := &http.Client{Timeout: probeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ctx := context.Background()
	findings := httpFindings(client, mode, base, projectID)
	if mode == "internal" {
		redisAddr, natsURL := os.Getenv("RANKR_REDIS_ADDR"), os.Getenv("RANKR_NATS_URL")
		if _, _, err := net.SplitHostPort(redisAddr); err != nil {
			redisAddr = "127.0.0.1:0"
		}
		maxLag := uint64(500)
		if value := os.Getenv("RANKR_MAX_CONSUMER_LAG"); value != "" {
			maxLag, err = strconv.ParseUint(value, 10, 64)
			if err != nil {
				return fmt.Errorf("invalid RANKR_MAX_CONSUMER_LAG")
			}
		}
		findings = append(findings, natsFindings(ctx, natsURL, os.Getenv("RANKR_RAW_CONSUMER"), maxLag)...)
		redisClient := redis.NewClient(&redis.Options{
			Addr: redisAddr, Password: os.Getenv("RANKR_REDIS_PASSWORD"),
			DialTimeout: probeTimeout, ReadTimeout: probeTimeout, WriteTimeout: probeTimeout,
		})
		defer redisClient.Close()
		probe, cancel := context.WithTimeout(ctx, probeTimeout)
		fresh, err := redisClient.Exists(probe, leaderboardcache.FreshnessKey(projectID)).Result()
		cancel()
		switch {
		case err != nil:
			findings = append(findings, "Leaderboard cache: Redis probe failed")
		case fresh == 0:
			findings = append(findings, "Leaderboard cache: no successful refresh in 3 minutes")
		}
	}
	if len(findings) == 0 {
		return nil
	}
	report := fmt.Sprintf("Rankr %s · %s · project %d\n%s", mode, base, projectID, strings.Join(findings, "\n"))
	if err := notify(client, "https://api.telegram.org/bot"+url.PathEscape(token)+"/sendMessage", chat, thread, report); err != nil {
		return fmt.Errorf("%s\n%w", report, err)
	}
	return fmt.Errorf("%s", report)
}

func httpFindings(client *http.Client, mode, base string, projectID uint64) []string {
	paths := []string{"/health/auth", "/health/contributor", "/health/leaderboardscoring", "/health/leaderboardstat", "/health/project", "/health/webhook"}
	if mode == "external" {
		paths = []string{"/github-webhook/health-check", fmt.Sprintf("/v1/leaderboard/public/%d?page_size=1", projectID)}
	}
	var findings []string
	for _, path := range paths {
		resp, err := client.Get(base + path)
		if err != nil {
			findings = append(findings, fmt.Sprintf("Health %s: request failed", path))
			continue
		}
		switch {
		case resp.StatusCode != http.StatusOK:
			findings = append(findings, fmt.Sprintf("Health %s: HTTP %d", path, resp.StatusCode))
		case strings.HasPrefix(path, "/v1/leaderboard/public/"):
			var result struct {
				Rows []json.RawMessage
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || result.Rows == nil {
				findings = append(findings, "Health "+path+": expected a leaderboard rows array")
			}
		}
		_ = resp.Body.Close()
	}
	return findings
}

func natsFindings(ctx context.Context, natsURL, rawConsumer string, maxLag uint64) []string {
	if natsURL == "" {
		return []string{"NATS consumer lag and DLQ size: address unavailable"}
	}
	conn, err := nats.Connect(natsURL, nats.Timeout(probeTimeout))
	if err != nil {
		return []string{"NATS consumer lag and DLQ size: connection failed"}
	}
	defer conn.Close()
	js, err := jetstream.New(conn, jetstream.WithDefaultTimeout(probeTimeout))
	if err != nil {
		return []string{"NATS consumer lag and DLQ size: JetStream initialization failed"}
	}
	processed := topicsname.StreamNameLeaderboardscoringProcessedEvents
	consumers := [][2]string{{processed, "batch-processor"}}
	var findings []string
	if rawConsumer != "" {
		// rankr_raw_events is the subject; the stream name (EVENTS_STREAM) is set by webhook config.
		if raw, err := js.StreamNameBySubject(ctx, topicsname.StreamNameRawEvents); err == nil {
			consumers = append(consumers, [2]string{raw, rawConsumer})
		} else {
			findings = append(findings, "NATS consumer lag: cannot inspect "+rawConsumer)
		}
	}
	for _, entry := range consumers {
		consumer, err := js.Consumer(ctx, entry[0], entry[1])
		if err != nil {
			findings = append(findings, "NATS consumer lag: cannot inspect "+entry[1])
			continue
		}
		info := consumer.CachedInfo()
		lag := info.NumPending + uint64(info.NumAckPending)
		if lag > maxLag {
			findings = append(findings, fmt.Sprintf("NATS consumer lag: %s has %d outstanding (limit %d)", entry[1], lag, maxLag))
		}
	}
	info, err := js.Stream(ctx, processed)
	if err == nil {
		var state *jetstream.StreamInfo
		state, err = info.Info(ctx, jetstream.WithSubjectFilter(topicsname.TopicProcessedScoreEventsDLQ))
		if err == nil {
			if size := state.State.Subjects[topicsname.TopicProcessedScoreEventsDLQ]; size != 0 {
				findings = append(findings, fmt.Sprintf("NATS DLQ size: %d processed score events", size))
			}
		}
	}
	if err != nil {
		findings = append(findings, "NATS DLQ size: cannot inspect processed stream")
	}
	return findings
}

func notify(client *http.Client, endpoint, chat string, thread uint64, message string) error {
	resp, err := client.PostForm(endpoint, url.Values{
		"chat_id": {chat}, "message_thread_id": {strconv.FormatUint(thread, 10)}, "text": {message},
	})
	if err != nil {
		// HTTP errors can contain the endpoint, which includes the bot token.
		return errors.New("telegram request failed")
	}
	defer resp.Body.Close()
	var result struct{ OK bool }
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || !result.OK {
		return fmt.Errorf("telegram rejected the alert (HTTP %d)", resp.StatusCode)
	}
	return nil
}
