#!/usr/bin/env bash
# Resolve the current private container IPs before each check on the stage host.
set -euo pipefail
dir="$(cd "$(dirname "$0")" && pwd)"
env_file="${ENV_FILE:-$dir/.env.stage}"

address() {
    local id
    id="$(docker compose --env-file "$env_file" -f "$dir/docker-compose.yml" ps -aq "$1" || true)"
    # An absent container is still a failed probe and should send an alert.
    if [[ -n "$id" ]]; then
        docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$id" || true
    fi
}

redis_host="$(address redis)"
nats_host="$(address nats)"
export RANKR_REDIS_ADDR="${redis_host:+$redis_host:6379}"
export RANKR_NATS_URL="${nats_host:+nats://$nats_host:4222}"
port="$(sed -n 's/^GATEWAY_PORT=//p' "$env_file" 2>/dev/null || true)"
exec "${RANKR_MONITOR_BIN:-/usr/local/bin/rankr-monitor}" internal "http://127.0.0.1:${port:-8088}" "$1"
