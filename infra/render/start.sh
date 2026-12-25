#!/usr/bin/env bash
set -euo pipefail

export APP_ORIGIN="${APP_ORIGIN:-${RENDER_EXTERNAL_URL:-}}"
: "${APP_ORIGIN:?Set APP_ORIGIN or use the Render service URL}"
: "${DATABASE_URL:?Set the Render PostgreSQL connection URL}"
: "${LIVEKIT_HOST:?Set the public LiveKit WSS endpoint}"
: "${LIVEKIT_API_KEY:?Set the LiveKit API key}"
: "${LIVEKIT_API_SECRET:?Set the LiveKit API secret}"

if [[ "$LIVEKIT_HOST" != wss://* ]]; then
  printf '%s\n' 'LIVEKIT_HOST must use wss:// on Render.' >&2
  exit 1
fi

export CORS_ORIGINS="${CORS_ORIGINS:-$APP_ORIGIN}"
export TRUSTED_PROXY_CIDRS=127.0.0.1/32

mkdir -p /srv/api/data/uploads
chown app:app /srv/api/data /srv/api/data/uploads

children=()
cleanup() {
  if (( ${#children[@]} > 0 )); then
    kill -TERM "${children[@]}" 2>/dev/null || true
    wait "${children[@]}" 2>/dev/null || true
  fi
}

trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

(
  cd /srv/api
  exec su-exec app:app env API_BIND_HOST=127.0.0.1 PORT=8080 ENV=production /usr/local/bin/airtalk
) &
children+=("$!")

(
  cd /srv/web
  exec su-exec app:app env HOSTNAME=127.0.0.1 PORT=3000 node apps/web/server.js
) &
children+=("$!")

su-exec app:app caddy run --config /etc/airtalk/Caddyfile --adapter caddyfile &
children+=("$!")

# Render restarts this container if any of its three required processes exits.
wait -n "${children[@]}"
exit 1
