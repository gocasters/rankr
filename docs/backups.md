# Postgres backups and leaderboard recovery

## Daily backup

Run `deploy/script/backup.sh SSH_HOST STACK_NAME POSTGRES_CONTAINER REDIS_CONTAINER` on the app host. It takes a Postgres cluster dump and a Redis RDB snapshot. It uploads both to a separate host over SSH and publishes a timestamped archive after checking the upload. The destination retains 30 days of archives and prunes expired files after each successful upload.

Postgres waits up to 10 seconds per table lock. Each capture, compression, upload and follow-up SSH step has a 15-minute deadline by default, plus a five-second termination grace period. Set `RANKR_BACKUP_TIMEOUT_SECONDS` for larger backups. Both hosts need `timeout`. Capture and upload failures return a nonzero status before the publication step. An interrupted SSH session may leave a hidden staging file, which is removed by retention after it is over one day old.

Use a dedicated backup account on a different host with encrypted storage and a private home directory. Install its SSH host key and configure a noninteractive SSH key for the account running the timer. `SSH_HOST` is a host alias defined in that account's SSH configuration. The app host needs enough free temporary space for the uncompressed dumps and archive. The source Redis CLI uses the container's `REDISCLI_AUTH` if configured. The script leaves Postgres role password hashes out of the archive. Keep the database credentials separately in the deployment secret store.

Example crontab for the service account on the production host, using the existing production infrastructure container names:

```cron
15 2 * * * /opt/rankr/deploy/script/backup.sh rankr-backup production shared-postgres shared-redis
```

Stage uses the same command with its own stack label and container names from `docker compose ps`. Send cron failures to the operations log or mail for that account. Verify the first run by checking for a nonempty archive on the backup host. Both databases and Redis can lose writes newer than the chosen backup, and the stores are captured at different times.

## Restore drill

Run `deploy/script/backup-drill.sh` with Docker, the stage Postgres image and Redis 8. The drill uses fixture data and an isolated local directory as the SSH destination. It restores two databases and checks their data using the restored application role. It rebuilds Redis from the RDB, enables AOF, and verifies that a second Redis container reads the expected leaderboard score from the AOF. The drill passed locally and in isolated containers on the stage host on 2026-11-29.

To drill a downloaded archive, check its recorded timestamp and extract it into a private directory. Provision a fresh Postgres cluster with the same major version and a bootstrap admin name absent from the source cluster. Run the SQL through `psql` with `ON_ERROR_STOP`:

```bash
umask 077
mkdir rankr-restore
tar -xzf downloaded-backup.tar.gz -C rankr-restore
docker exec -i rankr-pg-restore psql -X -v ON_ERROR_STOP=1 \
  -U rankr_restore -d postgres < rankr-restore/postgres.sql
```

Check application tables and ownership in each restored database. Before a real cutover, set the service-role passwords from the secret store and confirm that each service can connect to the new cluster.

## Rebuild Redis from the backup

Use an empty Redis data volume and an isolated temporary container with the same Redis major version. Start with AOF disabled so Redis loads the RDB. Regenerate AOF for the stage and production startup settings.

```bash
docker create --name rankr-redis-restore --network none \
  -v rankr-redis-restored:/data redis:8.0-alpine \
  redis-server --save '' --appendonly no
docker cp rankr-restore/redis.rdb rankr-redis-restore:/data/dump.rdb
docker start rankr-redis-restore
docker exec rankr-redis-restore redis-cli ZREVRANGE leaderboard:global:all_time 0 4 WITHSCORES
docker exec rankr-redis-restore redis-cli CONFIG SET appendonly yes
docker exec rankr-redis-restore redis-cli INFO persistence
```

Wait for `aof_rewrite_in_progress:0`, `aof_rewrite_scheduled:0`, and `aof_last_bgrewrite_status:ok`. Check that `/data/appendonlydir/appendonly.aof.manifest` exists, then stop the temporary container. For a real cutover, point the normal Redis service at the restored volume while writers are stopped. Confirm that the global and project scores match the backup and that the leaderboardstat scheduler refreshes the public cache after startup.
