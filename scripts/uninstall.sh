#!/usr/bin/env bash
# Remove Omaremote for the current user. Settings in ~/.config/omaremote and
# the activity log in ~/.local/state/omaremote are kept; delete them by hand
# to forget the bot token and PIN.
set -euo pipefail
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
PLUGIN_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/plugins/sar1k.omaremote"

systemctl --user disable --now omaremote.service 2>/dev/null || true
rm -f "$UNIT_DIR/omaremote.service"
systemctl --user daemon-reload
rm -f "$HOME/.local/bin/omaremote"
rm -rf "$PLUGIN_DIR" "$HOME/.local/share/doc/omaremote"
echo "Omaremote removed. Settings kept in ${XDG_CONFIG_HOME:-$HOME/.config}/omaremote"
