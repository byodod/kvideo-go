#!/usr/bin/env bash
# Deploy the Go build to a Linux host over SSH (systemd, port 3002 by default).
#
# Usage:
#   KVIDEO_HOST=root@your-server.example.com \
#   KVIDEO_SSH_PORT=22 \
#   KVIDEO_KEY="$HOME/.ssh/id_ed25519" \
#   ./deploy/deploy.sh
#
# All connection details come from the environment (or arguments), so no
# infrastructure identifiers are baked into the repository.
set -euo pipefail

HOST="${KVIDEO_HOST:-${1:-}}"
SSH_PORT="${KVIDEO_SSH_PORT:-${2:-22}}"
KEY="${KVIDEO_KEY:-${3:-$HOME/.ssh/id_ed25519}}"
REMOTE_DIR="${KVIDEO_REMOTE_DIR:-/opt/kvideo-go}"

if [ -z "$HOST" ]; then
  echo "error: set KVIDEO_HOST (e.g. KVIDEO_HOST=root@host) or pass it as the first argument" >&2
  exit 1
fi

SSH_OPTS=(-p "$SSH_PORT" -o BatchMode=yes)
SCP_OPTS=(-P "$SSH_PORT" -o BatchMode=yes)
if [ -f "$KEY" ]; then
  SSH_OPTS+=(-i "$KEY")
  SCP_OPTS+=(-i "$KEY")
fi

echo "==> building linux/amd64 binary"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/kvideo-linux ./cmd/kvideo
ls -lh dist/kvideo-linux

echo "==> uploading to $HOST:$REMOTE_DIR"
ssh "${SSH_OPTS[@]}" "$HOST" "mkdir -p $REMOTE_DIR/data && (id kvideo >/dev/null 2>&1 || useradd -r -s /usr/sbin/nologin kvideo)"
scp "${SCP_OPTS[@]}" dist/kvideo-linux "$HOST:$REMOTE_DIR/kvideo.new"
scp "${SCP_OPTS[@]}" deploy/kvideo-go.service "$HOST:/etc/systemd/system/kvideo-go.service"

echo "==> switching binary and starting service"
ssh "${SSH_OPTS[@]}" "$HOST" bash -s <<'REMOTE'
set -euo pipefail
cd /opt/kvideo-go
if [ ! -f .env ]; then
  cat > .env <<'ENV'
ADMIN_PASSWORD=change-me
PREMIUM_PASSWORD=
NEXT_PUBLIC_SITE_NAME=KVideo
NEXT_PUBLIC_SITE_TITLE=KVideo - 视频聚合平台
NEXT_PUBLIC_SITE_DESCRIPTION=视频聚合平台
PORT=3002
DATA_DIR=/opt/kvideo-go/data
PROBE_INTERVAL_MS=300000
MEDIA_CACHE_MB=48
COOKIE_SECURE=true
ENV
  chown kvideo:kvideo .env && chmod 600 .env
  echo "!! generated a default .env (ADMIN_PASSWORD=change-me) — change it now"
fi
[ -f kvideo ] && cp -f kvideo kvideo.prev || true
mv -f kvideo.new kvideo
chmod 755 kvideo
chown -R kvideo:kvideo /opt/kvideo-go
systemctl daemon-reload
systemctl enable --now kvideo-go
sleep 1
systemctl --no-pager --lines=5 status kvideo-go || true
curl -s -o /dev/null -w 'local health: %{http_code}\n' http://127.0.0.1:3002/api/ping || true
REMOTE

echo "==> done. nginx snippet: deploy/nginx-kvideo-go.conf"
