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
if [[ -d "$PLUGIN_DIR" ]] && command -v omarchy >/dev/null; then
  # Unloads the widget from the shell and removes its folder.
  omarchy plugin remove sar1k.omaremote --yes >/dev/null 2>&1 || rm -rf "$PLUGIN_DIR"
else
  rm -rf "$PLUGIN_DIR"
fi
rm -rf "$HOME/.local/share/doc/omaremote"
# This script's own installed copy (install.sh puts it there).
rm -f "$HOME/.local/share/omaremote/uninstall.sh"
rmdir "$HOME/.local/share/omaremote" 2>/dev/null || true
echo "Omaremote removed. Settings kept in ${XDG_CONFIG_HOME:-$HOME/.config}/omaremote"
