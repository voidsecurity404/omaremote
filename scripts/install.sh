#!/usr/bin/env bash
# Install Omaremote for the current user:
#   ~/.local/bin/omaremote, a systemd user service, and the bar widget.
#
#   scripts/install.sh [--no-widget] [path/to/omaremote-binary]
#
# Without a binary it is built from source (needs Go). The WebApp is embedded
# in the binary, so Node is only needed to change the WebApp.
#
# The bar widget is left alone when it was added from the Omarchy plugin
# marketplace (`omarchy plugin add`, a git checkout): `omarchy plugin update`
# keeps that one current. --no-widget skips it altogether.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN_DIR="$HOME/.local/bin"
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
PLUGIN_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/plugins/sar1k.omaremote"
DOC_DIR="$HOME/.local/share/doc/omaremote"
DATA_DIR="$HOME/.local/share/omaremote"

say() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m!!\033[0m %s\n' "$*" >&2; }

widget=1
binary=""
for arg in "$@"; do
  case "$arg" in
    --no-widget) widget=0 ;;
    -h | --help) sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) warn "unknown option: $arg"; exit 2 ;;
    *) binary=$arg ;;
  esac
done
if [[ -d "$PLUGIN_DIR/.git" ]] && ((widget)); then
  say "The bar widget comes from the Omarchy plugin marketplace; leaving it as it is"
  say "(update it with: omarchy plugin update sar1k.omaremote)"
  widget=0
fi

if [[ -z "$binary" ]]; then
  command -v go >/dev/null || { warn "Go is needed to build: sudo pacman -S go"; exit 1; }
  say "Building omaremote"
  (cd "$ROOT" && go build -trimpath -ldflags "-s -w" -o bin/omaremote ./cmd/omaremote)
  binary="$ROOT/bin/omaremote"
fi

say "Installing $BIN_DIR/omaremote"
install -Dm755 "$binary" "$BIN_DIR/omaremote.new"
mv -f "$BIN_DIR/omaremote.new" "$BIN_DIR/omaremote"

say "Installing the systemd user service"
install -Dm644 "$ROOT/packaging/systemd/omaremote.service" "$UNIT_DIR/omaremote.service"
install -Dm644 "$ROOT/README.md" "$DOC_DIR/README.md"
# The release folder may be temporary: keep the uninstaller.
install -Dm755 "$ROOT/scripts/uninstall.sh" "$DATA_DIR/uninstall.sh"
systemctl --user daemon-reload
systemctl --user enable omaremote.service >/dev/null
systemctl --user restart omaremote.service

install_widget() {
  say "Installing the bar widget"
  # Stage outside the plugins folder: the shell scans every folder in it, and
  # would register a temporary copy under its own path.
  mkdir -p "$(dirname "$PLUGIN_DIR")"
  stage=$(mktemp -d "$(dirname "$(dirname "$PLUGIN_DIR")")/.omaremote-plugin.XXXXXX")
  trap 'rm -rf "$stage"' EXIT
  cp -r "$ROOT/plugin/sar1k.omaremote/." "$stage/"
  rm -rf "$stage/tests"
  chmod 755 "$stage"
  updating=0
  [[ -d "$PLUGIN_DIR" ]] && updating=1
  rm -rf "$PLUGIN_DIR"
  mv "$stage" "$PLUGIN_DIR"
  if command -v omarchy >/dev/null; then
    omarchy plugin validate "$PLUGIN_DIR" >/dev/null || warn "plugin validation reported a problem"
    # The shell needs a moment to discover a newly copied plugin.
    placed=0
    for _ in $(seq 1 20); do
      if omarchy bar put sar1k.omaremote --section right >/dev/null 2>&1; then placed=1; break; fi
      sleep 0.5
    done
    ((placed)) || warn "could not add the widget to the bar; run: omarchy bar put sar1k.omaremote"
    # A running widget keeps its compiled QML across a plugin reload, so new
    # code only shows after the shell restarts.
    if ((updating)); then
      say "Restarting the Omarchy shell to load the new widget"
      omarchy restart shell >/dev/null 2>&1 || warn "restart the shell to see the new widget: omarchy restart shell"
    fi
  fi
}
if ((widget)); then install_widget; fi

if ! command -v cloudflared >/dev/null; then
  warn "cloudflared is not installed: the Telegram Mini App needs it for its public HTTPS link."
  warn "Install it with: sudo pacman -S cloudflared"
fi

for _ in $(seq 1 30); do
  "$BIN_DIR/omaremote" status >/dev/null 2>&1 && break
  sleep 0.2
done
"$BIN_DIR/omaremote" status || true
cat <<'MSG'

Next: click the Omaremote icon in the bar, paste your bot token from
@BotFather and your numeric Telegram ID (ask @userinfobot), pick Русский or
English, then open your bot in Telegram and press Start.
MSG
