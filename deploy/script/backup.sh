#!/usr/bin/env bash
set -euo pipefail
umask 077

if [[ $# != 4 || ! $1 =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]*$ || ! $2 =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]*$ ]]; then
    echo "Usage: $0 SSH_HOST STACK_NAME POSTGRES_CONTAINER REDIS_CONTAINER" >&2
    exit 2
fi

host="$1"
stack="$2"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
archive="$(date -u +%Y%m%dT%H%M%SZ).tar.gz"

docker exec "$3" sh -ec '
    exec pg_dumpall --no-role-passwords --no-password -U "$POSTGRES_USER"
' > "$scratch/postgres.sql"

# The CLI writes a temporary file inside the container before publishing it.
docker exec "$4" sh -ec '
    dir="$(mktemp -d)"
    trap "rm -rf -- \"\$dir\"" EXIT
    redis-cli --rdb "$dir/redis.rdb" >&2
    cat "$dir/redis.rdb"
' > "$scratch/redis.rdb"
test -s "$scratch/postgres.sql"
test -s "$scratch/redis.rdb"

tar -C "$scratch" -czf "$scratch/$archive" postgres.sql redis.rdb
ssh -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=3 "$host" "
    set -eu
    umask 077
    dest=rankr-backups/$stack
    mkdir -p -- \"\$dest\"
    tmp=\$(mktemp \"\$dest/.upload.XXXXXXXX\")
    trap 'rm -f -- \"\$tmp\"' EXIT
    cat > \"\$tmp\"
    gzip -t -- \"\$tmp\"
    ln -- \"\$tmp\" \"\$dest/$archive\"
    find \"\$dest\" -maxdepth 1 -type f -name '????????T??????Z.tar.gz' -mtime +29 -delete
" < "$scratch/$archive"
echo "Stored $host:rankr-backups/$stack/$archive"
