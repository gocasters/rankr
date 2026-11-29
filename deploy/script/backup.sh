#!/usr/bin/env bash
set -euo pipefail
umask 077

if [[ $# != 4 || ! $1 =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]*$ || ! $2 =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]*$ ]]; then
    echo "Usage: $0 SSH_HOST STACK_NAME POSTGRES_CONTAINER REDIS_CONTAINER" >&2
    exit 2
fi

host="$1"
stack="$2"
seconds="${RANKR_BACKUP_TIMEOUT_SECONDS:-900}"
if [[ ! "$seconds" =~ ^[1-9][0-9]*$ ]]; then
    echo 'RANKR_BACKUP_TIMEOUT_SECONDS must be a positive integer' >&2
    exit 2
fi
deadline="${seconds}s"
ssh_opts=(-T -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=3)

run_step() {
    local step="$1" status
    shift
    if timeout -k 5s "$deadline" "$@"; then
        return 0
    else
        status=$?
    fi
    printf 'Backup %s failed (exit %s)\n' "$step" "$status" >&2
    return "$status"
}

scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
archive="$(date -u +%Y%m%dT%H%M%SZ).tar.gz"

run_step 'Postgres capture' docker exec "$3" sh -ec '
    exec timeout -k 5s "$1" pg_dumpall --lock-wait-timeout=10s --no-role-passwords --no-password -U "$POSTGRES_USER"
' sh "$deadline" > "$scratch/postgres.sql"

# The CLI writes a temporary file inside the container before publishing it.
run_step 'Redis capture' docker exec "$4" sh -ec '
    dir="$(mktemp -d)"
    trap "rm -rf -- \"\$dir\"" EXIT
    timeout -k 5s "$1" redis-cli --rdb "$dir/redis.rdb" >&2
    cat "$dir/redis.rdb"
' sh "$deadline" > "$scratch/redis.rdb"
test -s "$scratch/postgres.sql"
test -s "$scratch/redis.rdb"

run_step compression tar -C "$scratch" -czf "$scratch/$archive" postgres.sql redis.rdb

# Publish only after SSH confirms that staging and validation succeeded.
staged="$(run_step upload ssh "${ssh_opts[@]}" "$host" "
    set -eu
    umask 077
    dest=rankr-backups/$stack
    mkdir -p -- \"\$dest\"
    tmp=\$(mktemp \"\$dest/.upload.XXXXXXXX\")
    trap 'rm -f -- \"\$tmp\"' EXIT
    timeout -k 5s '$deadline' sh -ec 'cat > \"\$1\"; gzip -t -- \"\$1\"' sh \"\$tmp\"
    printf '%s\\n' \"\${tmp##*/}\"
    trap - EXIT
" < "$scratch/$archive")"
if [[ ! "$staged" =~ ^\.upload\.[[:alnum:]]{8}$ ]]; then
    echo 'Backup host returned an invalid staged filename' >&2
    exit 1
fi

run_step publication ssh "${ssh_opts[@]}" "$host" "
    set -eu
    dest=rankr-backups/$stack
    tmp=\"\$dest/$staged\"
    trap 'rm -f -- \"\$tmp\"' EXIT
    ln -- \"\$tmp\" \"\$dest/$archive\"
" </dev/null
echo "Stored $host:rankr-backups/$stack/$archive"

run_step retention ssh "${ssh_opts[@]}" "$host" "
    find 'rankr-backups/$stack' -maxdepth 1 -type f \\
        \\( -name '????????T??????Z.tar.gz' -mtime +29 -o -name '.upload.????????' -mtime +0 \\) -delete
" </dev/null
