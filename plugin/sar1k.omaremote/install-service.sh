#!/usr/bin/env bash
# Installs or updates the Omaremote service, the program this bar widget
# controls. The widget's "Install Omaremote" and "Update the service" buttons
# run it in a visible terminal; you can also run it yourself:
#
#   bash ~/.config/omarchy/plugins/sar1k.omaremote/install-service.sh
#
# Any failure stops it. In order, it:
#
#  1. downloads the Omaremote release pinned below from GitHub and checks it
#     against the SHA-256 sum pinned below; nothing is extracted or run unless
#     the sum matches;
#  2. runs that release's installer without its copy of this widget: it puts
#     the program in ~/.local/bin/omaremote and runs it as the systemd user
#     service omaremote.service, started now and at every login (no root);
#  3. when cloudflared is missing (the Telegram Mini App needs it for its
#     HTTPS link), adds Arch's cloudflared package with Omarchy's
#     `omarchy pkg add cloudflared`, which asks for your password.
#
# Remove the service again with ~/.local/share/omaremote/uninstall.sh.
set -euo pipefail

# Pinned release; `make release` in github.com/voidsecurity404/omaremote
# updates these lines.
version=v0.1.3
sha256_x86_64=506deb1d7da285a3462babf4b15f06c4c7e60c4050c617bcf16a78297a806f1c
sha256_aarch64=1d33cd264da195329c8008dcdc7c7c99d5541bc28f1236cf8184d238575d618f

arch=$(uname -m)
case $arch in
  x86_64) sum=$sha256_x86_64 ;;
  aarch64) sum=$sha256_aarch64 ;;
  *) echo "Omaremote has no build for $arch (only x86_64 and aarch64)." >&2; exit 1 ;;
esac
name=omaremote-$version-linux-$arch
url=https://github.com/voidsecurity404/omaremote/releases/download/$version/$name.tar.gz

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "==> Downloading Omaremote $version ($arch)"
echo "    $url"
curl --fail --location --proto '=https' --tlsv1.2 --progress-bar -o "$tmp/$name.tar.gz" "$url"

echo "==> Checking its SHA-256 sum"
(cd "$tmp" && echo "$sum  $name.tar.gz" | sha256sum --check --strict -)

echo "==> Installing"
tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
"$tmp/$name/scripts/install.sh" --no-widget "$tmp/$name/bin/omaremote"

if ! command -v cloudflared >/dev/null \
  && [[ ! -x $HOME/.local/bin/cloudflared && ! -x $HOME/.local/share/omaremote/bin/cloudflared ]]; then
  echo "==> Adding cloudflared (the Mini App's HTTPS link): omarchy pkg add cloudflared"
  omarchy pkg add cloudflared
  "$HOME/.local/bin/omaremote" restart-tunnel >/dev/null 2>&1 || true
fi

echo
echo "Omaremote $version is installed. Click the Omaremote icon in the bar to set up the bot."
