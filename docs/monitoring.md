# Rankr monitoring

Build the same probe for the app host and for a separate host outside the stage network.

```bash
go build -o /usr/local/bin/rankr-monitor ./deploy/stage/monitor
```

Both hosts need `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, and `TELEGRAM_THREAD_ID` in a private environment file. Give the bot permission to send messages to the team's topic. The app host also needs `RANKR_REDIS_PASSWORD` when Redis requires one. Keep the file outside the repository, with mode 0600.

## Checks on the app host

Run every minute, passing the GitHub repository ID of a project registered in Rankr. The stage wrapper resolves the current Redis and NATS addresses through Docker so their ports can stay private. Replace the checkout and executable paths as needed.

```cron
* * * * * . /etc/rankr/monitor.env && /opt/rankr/deploy/stage/monitor.sh 123456
```

On another private topology, set `RANKR_REDIS_ADDR` and `RANKR_NATS_URL` and run `rankr-monitor internal BASE_URL PROJECT_ID` directly. The internal probe checks all six service health routes, JetStream's processed scoring consumer, the processed-score DLQ subject, and the public daily cache for the chosen project. An empty leaderboard counts as fresh after a successful refresh. Deploy a release whose leaderboardstat writes the freshness marker before enabling this probe: older releases never set it, so every run would report a stale cache. Allow three minutes for the first refresh on a new environment.

The lag includes pending and delivered-but-unacknowledged messages. It alerts above 500 by default. Set `RANKR_MAX_CONSUMER_LAG` to tune it. Set `RANKR_RAW_CONSUMER` to its durable name after the raw scoring consumer moves to JetStream ([#341](https://github.com/gocasters/rankr/pull/341)). The core NATS subscriber currently used for raw scoring exposes no JetStream lag.

## External uptime

The `Public uptime` GitHub Actions workflow runs every five minutes from outside the app network once the repository variables `RANKR_MONITOR_URL` and `RANKR_MONITOR_PROJECT_ID` are set. Configure `RANKR_MONITOR_TELEGRAM_BOT_TOKEN`, `RANKR_MONITOR_TELEGRAM_CHAT_ID`, and `RANKR_MONITOR_TELEGRAM_THREAD_ID` as repository secrets. Run the workflow manually to check it before relying on the schedule.

You can also run the probe from a separate host with a cron entry using the public HTTPS address. It checks the webhook's public health endpoint and expects a leaderboard response with a `rows` array.

```cron
* * * * * . /etc/rankr/monitor.env && /usr/local/bin/rankr-monitor external https://stage.rankr.gocasts.ir 123456
```

The environment file should use `export` for each value. A failed run exits nonzero and sends one alert with the failed checks to the Telegram topic. Two failures cannot send an alert: an invalid `RANKR_MAX_CONSUMER_LAG` stops the probe before any check, and a message Telegram rejects is lost. Both exit nonzero with the reason on stderr, so keep cron output (for example `>> /var/log/rankr-monitor.log 2>&1`) and check it. A continuing failure is reported on every run. Run both commands manually during rollout and use a deliberately unregistered project ID on stage to verify routing of the stale-cache alert.
