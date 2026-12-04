#!/bin/bash
set -euo pipefail

id kvideo >/dev/null 2>&1 || useradd -r -s /usr/sbin/nologin kvideo
install -d -o kvideo -g kvideo /opt/kvideo-go/data
[ -f /opt/kvideo-go/kvideo ] && cp -f /opt/kvideo-go/kvideo /opt/kvideo-go/kvideo.prev || true
install -m 755 -o root -g root /tmp/kvideo-go-linux /opt/kvideo-go/kvideo
install -m 644 /tmp/kvideo-go.service /etc/systemd/system/kvideo-go.service

if [ ! -f /opt/kvideo-go/.env ]; then
  ADMIN=$(grep '^ADMIN_PASSWORD=' /opt/kvideo/.env 2>/dev/null | cut -d= -f2- || true)
  PREMIUM=$(grep '^PREMIUM_PASSWORD=' /opt/kvideo/.env 2>/dev/null | cut -d= -f2- || true)
  DANMAKU=$(grep '^KVIDEO_DANMAKU_UPSTREAM=' /opt/kvideo/.env 2>/dev/null | cut -d= -f2- || true)
  {
    echo "ADMIN_PASSWORD=${ADMIN}"
    echo "PREMIUM_PASSWORD=${PREMIUM}"
    echo "KVIDEO_DANMAKU_UPSTREAM=${DANMAKU}"
    echo "NEXT_PUBLIC_SITE_NAME=KVideo"
    echo "NEXT_PUBLIC_SITE_TITLE=KVideo - 视频聚合平台"
    echo "NEXT_PUBLIC_SITE_DESCRIPTION=视频聚合平台"
    echo "PORT=3002"
    echo "DATA_DIR=/opt/kvideo-go/data"
    echo "PROBE_INTERVAL_MS=300000"
    echo "PROBE_TIMEOUT_MS=8000"
    echo "PROBE_CONCURRENCY=2"
    echo "MEDIA_CACHE_MB=48"
    echo "COOKIE_SECURE=true"
    echo "TRUST_PROXY=true"
  } > /opt/kvideo-go/.env
  echo "wrote default .env (reused old secrets)"
fi

chown -R kvideo:kvideo /opt/kvideo-go
chmod 600 /opt/kvideo-go/.env || true

systemctl daemon-reload
systemctl enable kvideo-go >/dev/null 2>&1
systemctl restart kvideo-go
sleep 2

echo "== status =="
systemctl is-active kvideo-go
echo "== ping =="
curl -s -o /dev/null -w 'local /api/ping -> %{http_code}\n' http://127.0.0.1:3002/api/ping || true
echo "== process =="
ps -o pid,rss,etimes,cmd -C kvideo --no-headers || true
echo "== log =="
journalctl -u kvideo-go -n 6 --no-pager -o cat || true
echo "== listening =="
ss -lntp | grep 3002 || true
