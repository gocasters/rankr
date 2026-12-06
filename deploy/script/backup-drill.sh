#!/usr/bin/env bash
# Exercise both restores using isolated Docker containers and fixture data.
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)"
scratch="$(mktemp -d)"
prefix="rankr-drill-${scratch##*.}"
pg_src="$prefix-pg-src"
pg_dst="$prefix-pg-dst"
redis_src="$prefix-redis-src"
redis_dst="$prefix-redis-dst"
volume="$prefix-redis-data"
trap 'docker rm -fv "$pg_src" "$pg_dst" "$redis_src" "$redis_dst" >/dev/null 2>&1 || true; docker volume rm "$volume" >/dev/null 2>&1 || true; rm -rf "$scratch"' EXIT
export RANKR_DRILL_REMOTE="$scratch/remote"
mkdir "$RANKR_DRILL_REMOTE" "$scratch/bin" "$scratch/data"
cat > "$scratch/bin/ssh" <<'STUB'
#!/usr/bin/env bash
set -eu
cd "$RANKR_DRILL_REMOTE"
bash -c "${!#}"
STUB
chmod +x "$scratch/bin/ssh"

pg_image="${DRILL_POSTGRES_IMAGE:-rankr-stage/postgres:17}"
redis_image="${DRILL_REDIS_IMAGE:-redis:8.0-alpine}"
for instance in "$pg_src:rankr_fixture" "$pg_dst:rankr_restore"; do
    docker run -d --network none --name "${instance%:*}" \
        --tmpfs /docker-entrypoint-initdb.d \
        -e "POSTGRES_USER=${instance#*:}" -e POSTGRES_HOST_AUTH_METHOD=trust "$pg_image" >/dev/null
done
pg() {
    local container="$1" admin="$2"
    shift 2
    docker exec -i "$container" psql -X -v ON_ERROR_STOP=1 -U "$admin" "$@"
}
wait_redis() {
    local container="$1" attempt
    for ((attempt=0; attempt<20; attempt++)); do
        if [[ "$(docker exec "$container" redis-cli PING 2>/dev/null)" == PONG ]]; then
            return 0
        fi
        sleep 1
    done
    echo "Redis fixture $container did not become ready" >&2
    return 1
}
for instance in "$pg_src:rankr_fixture" "$pg_dst:rankr_restore"; do
    for ((attempt=0; attempt<30; attempt++)); do
        # TCP is available only after the temporary init server has stopped.
        docker exec "${instance%:*}" pg_isready -h 127.0.0.1 -U "${instance#*:}" >/dev/null && break
        sleep 1
    done
    ((attempt < 30))
done
pg "$pg_src" rankr_fixture -d postgres <<'SQL'
CREATE ROLE app_fixture LOGIN;
CREATE DATABASE contributor_db OWNER app_fixture;
CREATE DATABASE leaderboardscoring_db OWNER app_fixture;
SQL
for database in contributor_db leaderboardscoring_db; do
    pg "$pg_src" rankr_fixture -d "$database" -c "SET ROLE app_fixture; CREATE TABLE fixture AS SELECT '$database'::text AS marker;"
done

docker run -d --network none --name "$redis_src" "$redis_image" >/dev/null
wait_redis "$redis_src"
[[ "$(docker exec "$redis_src" redis-cli ZADD leaderboard:global:all_time 17 42)" == 1 ]]
[[ "$(docker exec "$redis_src" redis-cli -n 2 SET fixture another-db)" == OK ]]
PATH="$scratch/bin:$PATH" "$dir/backup.sh" backup-fixture drill "$pg_src" "$redis_src"
tar -xz -C "$scratch/data" -f "$RANKR_DRILL_REMOTE"/rankr-backups/drill/*.tar.gz

pg "$pg_dst" rankr_restore -d postgres < "$scratch/data/postgres.sql" > /dev/null
for database in contributor_db leaderboardscoring_db; do
    [[ "$(pg "$pg_dst" app_fixture -d "$database" -Atc 'SELECT marker FROM fixture')" == "$database" ]]
done

docker volume create "$volume" >/dev/null
docker create --network none --name "$redis_dst" -v "$volume:/data" "$redis_image" redis-server --save "" --appendonly no >/dev/null
docker cp "$scratch/data/redis.rdb" "$redis_dst:/data/dump.rdb"
docker start "$redis_dst" >/dev/null
wait_redis "$redis_dst"
[[ "$(docker exec "$redis_dst" redis-cli ZSCORE leaderboard:global:all_time 42)" == 17 ]]
[[ "$(docker exec "$redis_dst" redis-cli -n 2 GET fixture)" == another-db ]]
[[ "$(docker exec "$redis_dst" redis-cli CONFIG SET appendonly yes)" == OK ]]
for ((attempt=0; attempt<20; attempt++)); do
    state="$(docker exec "$redis_dst" redis-cli --raw INFO persistence | tr -d '\r')"
    if grep -qx 'aof_rewrite_in_progress:0' <<< "$state" &&
        grep -qx 'aof_rewrite_scheduled:0' <<< "$state" &&
        grep -qx 'aof_last_bgrewrite_status:ok' <<< "$state"; then
        break
    fi
    sleep 1
done
((attempt < 20))
docker exec "$redis_dst" test -s /data/appendonlydir/appendonly.aof.manifest
# Prove the AOF can recover the score without the source RDB.
docker exec "$redis_dst" rm /data/dump.rdb
docker stop "$redis_dst" >/dev/null
docker rm "$redis_dst" >/dev/null
docker run -d --network none --name "$redis_dst" -v "$volume:/data" "$redis_image" redis-server --appendonly yes >/dev/null
wait_redis "$redis_dst"
[[ "$(docker exec "$redis_dst" redis-cli ZSCORE leaderboard:global:all_time 42)" == 17 ]]
echo 'Postgres and Redis restore drill passed'
