#!/usr/bin/env bash
# Write the bar widget into the root of its own repository: the form the
# Omarchy plugin marketplace lists and `omarchy plugin add <repo>` installs.
#
#   scripts/export-plugin.sh ../omaremote-omarchy-plugin
#
# The plugin repository is generated from this one: the widget from
# plugin/sar1k.omaremote (without its tests, which run here), its README and
# preview from packaging/omarchy-plugin, and LICENSE. Its .git is left alone;
# commit there afterwards.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
DEST=${1:?usage: scripts/export-plugin.sh <plugin-repo-dir>}
mkdir -p "$DEST"
rsync -a --delete --delete-excluded --filter='P /.git' --exclude=/tests \
  "$ROOT/plugin/sar1k.omaremote/" "$ROOT/packaging/omarchy-plugin/" "$ROOT/LICENSE" "$DEST/"
if command -v omarchy >/dev/null; then
  omarchy plugin validate "$DEST"
fi
echo "exported the widget to $DEST"
