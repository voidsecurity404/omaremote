#!/usr/bin/env bash
# Browser end-to-end test: a real daemon (isolated in a temp home) against a
# fake Telegram API, driven by headless Chromium over the DevTools protocol.
#
#   test/e2e/run.sh            # artifacts in a temp dir
#   OUT=/some/dir test/e2e/run.sh
#   TUNNEL=1 test/e2e/run.sh   # the same clicks through a real cloudflared
#                              # quick tunnel, as a phone sees the WebApp
#
# Without TUNNEL nothing is exposed to the internet: no tunnel runs and the
# WebApp listens on 127.0.0.1 only. With TUNNEL=1 the throwaway test daemon
# (its own temp home, fake Telegram) is reachable at a random
# trycloudflare.com name for the length of the run. The test never presses power, panic, input or clipboard
# buttons, so it is safe to run on your own desktop.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${OUT:-$(mktemp -d -t omaremote-e2e.XXXXXX)}
TOKEN="123456789:AAH-e2e_browser_test_token_000000000"
ADMIN=4242
SECRET="e2etestsecretpath0123456789abcdef"
TGPORT=${TGPORT:-18081}
WEBPORT=${WEBPORT:-18765}
CDPPORT=${CDPPORT:-19333}
CHROME=${CHROME:-$(command -v chromium || command -v google-chrome-stable || command -v chrome)}

mkdir -p "$OUT"
cd "$ROOT"
go build -o "$OUT/omaremote" ./cmd/omaremote
go build -o "$OUT/faketg" ./tools/faketg

export OMAREMOTE_HOME="$OUT/home"
rm -rf "$OMAREMOTE_HOME" "$OUT/chrome" "$OUT/shots"
mkdir -p "$OMAREMOTE_HOME/config"
chmod 700 "$OMAREMOTE_HOME" "$OMAREMOTE_HOME/config"
pids=()
cleanup() {
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
}
trap cleanup EXIT

# The tunnel rewrites Host to the local address, like the daemon's own
# cloudflared does, so the browser's Origin and the server's Host differ.
PUBLIC_URL="https://127.0.0.1:1"
APP_URL="http://127.0.0.1:$WEBPORT/$SECRET/"
if [[ ${TUNNEL:-0} == 1 ]]; then
  command -v cloudflared >/dev/null || { echo "cloudflared is not installed" >&2; exit 2; }
  cloudflared tunnel --no-autoupdate --url "http://127.0.0.1:$WEBPORT" --http-host-header "127.0.0.1:$WEBPORT" >"$OUT/cloudflared.log" 2>&1 &
  pids+=($!)
  PUBLIC_URL=""
  for _ in $(seq 1 60); do
    PUBLIC_URL=$(grep -o 'https://[a-z0-9-]*\.trycloudflare\.com' "$OUT/cloudflared.log" | head -1 || true)
    [[ -n $PUBLIC_URL ]] && break
    sleep 1
  done
  [[ -n $PUBLIC_URL ]] || { echo "cloudflared gave no tunnel name" >&2; tail -5 "$OUT/cloudflared.log" >&2; exit 1; }
  APP_URL="$PUBLIC_URL/$SECRET/"
  echo "tunnel: $PUBLIC_URL"
fi

# A stand-in for Claude Code: the real one must not run from tests.
cat > "$OUT/claude" <<'EOF'
#!/bin/bash
# Like the real one: its own full screen, scrolled by mouse wheel reports
# (which the terminal echoes here, so the test can read them).
printf '\e[?1049h\e[?1000h\e[?1002h\e[?1003h\e[?1006h'
echo "fake-claude ready"
while IFS= read -r line; do
  echo "got:${line//$'\e'/}"
  # Questions as Claude Code draws them, answered by a number or by arrows.
  if [[ $line == *ask-numbers* ]]; then
    printf '\e[2J\e[H────────────────────\n Bash command\n rm old.txt\n╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌\n Do you want to proceed?\n ❯ 1. Yes\n   2. Yes, and always allow\n      this folder\n   3. No\n\n esc to cancel'
    IFS= read -rsn1 k; printf '\e[2J\e[Hpicked:%s\n' "$k"
  fi
  if [[ $line == *ask-arrows* ]]; then
    at=0; o=("No, exit" "Yes, I trust this folder")
    while :; do
      printf '\e[2J\e[H────────────────────\n Trust this folder?\n\n'
      for i in 0 1; do [[ $i == "$at" ]] && printf ' ❯ %s\n' "${o[i]}" || printf '   %s\n' "${o[i]}"; done
      printf '\n enter to confirm · esc to cancel'
      IFS= read -rsn1 k; [[ -z $k ]] && break
      [[ $k == $'\e' ]] && { read -rsn2 k; [[ $k == '[B' ]] && at=1 || at=0; }
    done
    printf '\e[2J\e[Hchose:%s\n' "${o[at]}"
  fi
  if [[ $line == *work-long* ]]; then
    printf '\e[2J\e[Hworking\n  esc to interrupt'
    IFS= read -rsn1 k; [[ $k == $'\e' ]] && printf '\e[2J\e[Hinterrupted\n'
  fi
  if [[ $line == *edit-files* ]]; then
    d=$(dirname "$0")/e2e-edit; mkdir -p "$d"; printf 'title\nold line\nend\n' >"$d/notes.md"; rm -f "$d/made.txt"
    for f in notes.md made.txt; do echo '{"hook_event_name":"PreToolUse","tool_name":"Edit","tool_input":{"file_path":"'"$d/$f"'"}}' | "$(dirname "$0")/omaremote" claude-event; done
    printf 'title\nnew line\nend\nmore\n' >"$d/notes.md"; echo hello >"$d/made.txt"
    printf '\e[2J\e[Hworking\n  esc to interrupt'; sleep 1; printf '\e[2J\e[Hedited\n'
  fi
  # Reports like Claude Code's hooks; "later" gives time to look away.
  [[ $line == *later* ]] && sleep 3
  if [[ $line == *answer* ]]; then
    echo '{"hook_event_name":"Stop","session_id":"e2e","last_assistant_message":"e2e final answer"}' | "$(dirname "$0")/omaremote" claude-event
  fi
done
EOF
chmod +x "$OUT/claude"

cat > "$OMAREMOTE_HOME/config/config.json" <<EOF
{
  "admin_id": $ADMIN,
  "language": "en",
  "autostart": true,
  "telegram_api": "http://127.0.0.1:$TGPORT",
  "tunnel": {"provider": "manual", "public_url": "$PUBLIC_URL", "listen_addr": "127.0.0.1:$WEBPORT"},
  "alerts": {"online": true, "power": false, "battery": false, "temperature": false, "disk": false, "unauthorized": true, "forward_notifications": false},
  "privacy": {"notify_local_sessions": false, "notify_local_capture": false},
  "claude": {"enabled": true, "dir": "$OUT", "command": "$OUT/claude"},
  "files": {"upload_dir": "$OUT/uploads"}
}
EOF
cat > "$OMAREMOTE_HOME/config/secrets.json" <<EOF
{"bot_token": "$TOKEN", "path_secret": "$SECRET"}
EOF
chmod 600 "$OMAREMOTE_HOME/config/"*.json
# An hour and a half of history, with a gap where the computer slept.
mkdir -p "$OMAREMOTE_HOME/state"
python3 - "$OMAREMOTE_HOME/state/history.json" <<'PY'
import json, math, sys, time
now = int(time.time())
json.dump([{"t": now - 60 * i, "cpu": 35 + 30 * math.sin(i / 6), "mem": 40 + i / 5, "temp": 55 + 10 * math.sin(i / 9), "rx": 2e6 * (1 + math.sin(i / 4)), "tx": 2e5 * (1 + math.cos(i / 5))} for i in range(90, 0, -1) if not 25 < i < 35], open(sys.argv[1], "w"))
PY

"$OUT/faketg" -addr "127.0.0.1:$TGPORT" -token "$TOKEN" >"$OUT/faketg.log" 2>&1 &
pids+=($!)
"$OUT/omaremote" daemon >"$OUT/daemon.log" 2>&1 &
pids+=($!)

for _ in $(seq 1 100); do
  curl -fsS "http://127.0.0.1:$WEBPORT/$SECRET/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done
curl -fsS "http://127.0.0.1:$WEBPORT/$SECRET/healthz" >/dev/null
if [[ ${TUNNEL:-0} == 1 ]]; then
  for _ in $(seq 1 60); do
    curl -fsS "${APP_URL}healthz" >/dev/null 2>&1 && break
    sleep 2
  done
  curl -fsS "${APP_URL}healthz" >/dev/null
fi

"$CHROME" --headless=new --remote-debugging-port="$CDPPORT" --user-data-dir="$OUT/chrome" \
  --no-first-run --no-default-browser-check --disable-gpu --disable-extensions \
  --disable-background-networking --disable-sync --metrics-recording-only --mute-audio \
  about:blank >"$OUT/chrome.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 100); do
  curl -fsS "http://127.0.0.1:$CDPPORT/json/version" >/dev/null 2>&1 && break
  sleep 0.1
done

status=0
node "$ROOT/test/e2e/webapp.mjs" \
  --url "$APP_URL" --token "$TOKEN" --admin "$ADMIN" \
  --cdp "$CDPPORT" --tg "http://127.0.0.1:$TGPORT" --out "$OUT/shots" --home "$OUT" || status=$?

echo "artifacts: $OUT"
exit $status
