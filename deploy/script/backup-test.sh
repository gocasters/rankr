#!/usr/bin/env bash
# Regression test for upload, retention and failed dumps. Run from any directory.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/backup.sh"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export RANKR_BACKUP_TEST_DIR="$fixture"

cat > "$fixture/docker" <<'STUB'
#!/usr/bin/env bash
set -eu
case "$2" in
    test-postgres) printf 'SELECT 1;\n'; exit "${FAIL_DUMP:-0}";;
    test-redis) printf REDIS0001;;
    *) exit 1;;
esac
STUB
cat > "$fixture/ssh" <<'STUB'
#!/usr/bin/env bash
set -eu
cd "$RANKR_BACKUP_TEST_DIR/remote"
bash -c "${!#}"
STUB
chmod +x "$fixture/docker" "$fixture/ssh"
export PATH="$fixture:$PATH"
remote="$fixture/remote/rankr-backups/example"
mkdir -p "$remote"
touch -d '31 days ago' "$remote/20000101T000000Z.tar.gz"

bash "$script" backup.example.com example test-postgres test-redis
archives=("$remote"/*.tar.gz)
[[ "${#archives[@]}" == 1 && -s "${archives[0]}" ]]
[[ "$(tar -xOzf "${archives[0]}" postgres.sql)" == 'SELECT 1;' ]]
[[ "$(tar -xOzf "${archives[0]}" redis.rdb)" == REDIS0001 ]]
[[ "$(stat -c %a "${archives[0]}")" == 600 ]]
rm "${archives[0]}"

if FAIL_DUMP=1 bash "$script" backup.example.com example test-postgres test-redis; then
    echo 'a failed dump must fail the backup' >&2
    exit 1
fi
[[ -z "$(find "$remote" -type f -print)" ]]
echo 'backup checks passed'
