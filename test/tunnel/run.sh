#!/usr/bin/env bash
# Live check of the WebApp through a real cloudflared quick tunnel, with a
# fake Telegram so no bot token is needed. Uses an isolated daemon with a
# random token, path secret and PIN; your own settings are not touched.
# Needs cloudflared and internet access.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${OUT:-$(mktemp -d)}
mkdir -p "$OUT"
command -v cloudflared >/dev/null || { echo "cloudflared is not installed" >&2; exit 2; }
export OMAREMOTE_HOME="$OUT/home"
rm -rf "$OMAREMOTE_HOME" && mkdir -p "$OMAREMOTE_HOME/config"

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
TGPORT=$(free_port); WEBPORT=$(free_port)
ADMIN=$((100000000 + RANDOM * 1000 + RANDOM % 1000))
TOKEN="$((100000000 + RANDOM)):$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 35)"
SECRET=$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
PIN=$(printf '%06d' $((RANDOM * RANDOM % 1000000)))

go build -o "$OUT/omaremote" "$ROOT/cmd/omaremote"
go build -o "$OUT/faketg" "$ROOT/tools/faketg"
BIN="$OUT/omaremote"

cat >"$OMAREMOTE_HOME/config/config.json" <<JSON
{
  "admin_id": $ADMIN,
  "language": "en",
  "autostart": false,
  "telegram_api": "http://127.0.0.1:$TGPORT",
  "tunnel": {"provider": "cloudflared", "listen_addr": "127.0.0.1:$WEBPORT"},
  "alerts": {"online": false, "power": false, "battery": false, "temperature": false, "disk": false, "unauthorized": false, "forward_notifications": false},
  "privacy": {"notify_local_sessions": false, "notify_local_capture": false}
}
JSON
printf '{"bot_token": "%s", "path_secret": "%s"}\n' "$TOKEN" "$SECRET" >"$OMAREMOTE_HOME/config/secrets.json"
chmod 600 "$OMAREMOTE_HOME/config/"*.json

"$OUT/faketg" -addr "127.0.0.1:$TGPORT" -token "$TOKEN" >"$OUT/faketg.log" 2>&1 &
TGPID=$!
"$BIN" daemon >"$OUT/daemon.log" 2>&1 &
DPID=$!
cleanup() {
  "$BIN" disable >/dev/null 2>&1 || true
  kill "$DPID" "$TGPID" 2>/dev/null || true
  wait "$DPID" 2>/dev/null || true
  # The daemon stops its cloudflared; make sure nothing outlives the test.
  pkill -f -- "--url http://127.0.0.1:$WEBPORT" 2>/dev/null || true
}
trap cleanup EXIT
for _ in $(seq 1 50); do "$BIN" status >/dev/null 2>&1 && break; sleep 0.1; done
printf '%s\n' "$PIN" | "$BIN" pin set >/dev/null

echo "Starting a cloudflared quick tunnel (this takes 10–40 s)…"
t0=$(date +%s)
"$BIN" enable >/dev/null
url=""
for _ in $(seq 1 120); do
  st=$("$BIN" status --json)
  state=$(jq -r '.data.tunnel_state' <<<"$st")
  url=$(jq -r '.data.webapp_url // ""' <<<"$st")
  [[ $state == ready && -n $url ]] && break
  [[ $state == error ]] && echo "  tunnel error (retrying): $(jq -r '.data.tunnel_error' <<<"$st")"
  sleep 1
done
[[ $state == ready && -n $url ]] || { echo "tunnel never became ready (state=$state)"; tail -20 "$OUT/daemon.log"; exit 1; }
echo "  tunnel ready in $(( $(date +%s) - t0 )) s, bot state: $(jq -r '.data.bot_state' <<<"$st")"
note=$(jq -r '.data.tunnel_error // ""' <<<"$st")
[[ -n $note ]] && echo "  daemon note: $note"
printf '  curl: '
curl -s -o /dev/null -w '%{http_code} in %{time_total}s via %{remote_ip}\n' --max-time 20 "$url" || echo "failed ($?)"

menu=$(curl -fsS "http://127.0.0.1:$TGPORT/_test/calls?since=0" | jq -r '[.[] | select(.method=="setChatMenuButton")] | last | .params.menu_button.web_app.url // ""' 2>/dev/null || true)
if [[ $menu == "$url" ]]; then echo "  ✓ bot menu button points at the new link"; else echo "  ✗ bot menu button is '$menu'"; fi

node "$ROOT/test/tunnel/check.mjs" "$url" "$TOKEN" "$ADMIN" "$PIN"
