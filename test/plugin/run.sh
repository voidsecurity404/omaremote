#!/usr/bin/env bash
# GUI test of the bar widget: runs the real Panel.qml in Quickshell (needs a
# Wayland session; the window stays hidden) against an isolated daemon, so
# your own Omaremote settings are never touched.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${OUT:-$(mktemp -d)}
mkdir -p "$OUT"
export OMAREMOTE_HOME="$OUT/home"
rm -rf "$OMAREMOTE_HOME" && mkdir -p "$OMAREMOTE_HOME/config"
[[ -n ${WAYLAND_DISPLAY:-} && -n ${OMARCHY_PATH:-} ]] || { echo "needs a running Omarchy (Wayland) session" >&2; exit 2; }

go build -o "$OUT/omaremote" "$ROOT/cmd/omaremote"
export OMAREMOTE_CLI="$OUT/omaremote"
# No token: the daemon never talks to Telegram. No tunnel, no forwarding.
cat >"$OMAREMOTE_HOME/config/config.json" <<'JSON'
{"language":"en","tunnel":{"provider":"none"},"privacy":{"notify_local_sessions":false,"notify_local_capture":false},"alerts":{"forward_notifications":false}}
JSON

"$OMAREMOTE_CLI" daemon >"$OUT/daemon.log" 2>&1 &
export OMAREMOTE_TEST_DAEMON_PID=$!
cleanup() {
  pkill -f -- "$OMAREMOTE_CLI daemon" 2>/dev/null || true
  kill "$OMAREMOTE_TEST_DAEMON_PID" 2>/dev/null || true
  [[ -n ${qsdir:-} ]] && rm -rf "$qsdir"
}
trap cleanup EXIT
for _ in $(seq 1 50); do "$OMAREMOTE_CLI" status >/dev/null 2>&1 && break; sleep 0.1; done

qsdir=$(mktemp -d)
for item in "$OMARCHY_PATH"/shell/*; do
  [[ $(basename "$item") == shell.qml ]] || ln -s "$item" "$qsdir/$(basename "$item")"
done
url="file://$ROOT/plugin/sar1k.omaremote/Panel.qml"
sed "s|@WIDGET_URL@|$url|" "$ROOT/test/plugin/Harness.qml" >"$qsdir/shell.qml"

echo "Omaremote bar widget GUI test"
timeout 120 quickshell -p "$qsdir" --no-color >"$OUT/quickshell.log" 2>&1 || true
grep -o 'HARNESS .*' "$OUT/quickshell.log" | sed 's/^HARNESS /  /; s/^  PASS /  ✓ /; s/^  FAIL /  ✗ /'
grep -E 'sar1k.omaremote/.*(Error|error|Warning)|TypeError|ReferenceError' "$OUT/quickshell.log" | sed 's/^/  qml: /' || true
result=$(grep -o 'HARNESS RESULT [0-9]*/[0-9]*' "$OUT/quickshell.log" | awk '{print $3}')
[[ -n $result && ${result%/*} == "${result#*/}" ]] || { echo "logs: $OUT"; exit 1; }
