#!/usr/bin/env bash
# Build the release archives into dist/ (Linux x86_64 and aarch64):
#   omaremote-<version>-linux-<arch>.tar.gz   binary, install/uninstall scripts,
#                                             systemd unit, bar widget, docs
#   SHA256SUMS
# Each archive installs with: scripts/install.sh bin/omaremote
#
# Built from a release tag (vX.Y.Z), it then pins the bar widget's installer
# (plugin/sar1k.omaremote/install-service.sh and Model.js) to these archives;
# commit that, then publish the plugin repository (make plugin-repo).
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION=${VERSION:-$(git -C "$ROOT" describe --tags --dirty 2>/dev/null || echo 0.1.2)}
COMMIT=$(git -C "$ROOT" rev-parse --short HEAD)
OUT="$ROOT/dist"
rm -rf "$OUT"
mkdir -p "$OUT"

for target in amd64:x86_64 arm64:aarch64; do
  goarch=${target%%:*}
  arch=${target##*:}
  name="omaremote-$VERSION-linux-$arch"
  stage="$OUT/$name"
  mkdir -p "$stage/bin" "$stage/scripts" "$stage/packaging/systemd" "$stage/plugin"
  CGO_ENABLED=0 GOOS=linux GOARCH=$goarch go build -C "$ROOT" -trimpath \
    -ldflags "-s -w -X omaremote/internal/version.Version=$VERSION -X omaremote/internal/version.Commit=$COMMIT" \
    -o "$stage/bin/omaremote" ./cmd/omaremote
  cp "$ROOT/scripts/install.sh" "$ROOT/scripts/uninstall.sh" "$stage/scripts/"
  cp "$ROOT/packaging/systemd/omaremote.service" "$stage/packaging/systemd/"
  cp -r "$ROOT/plugin/sar1k.omaremote" "$stage/plugin/"
  rm -rf "$stage/plugin/sar1k.omaremote/tests"
  cp "$ROOT/README.md" "$ROOT/LICENSE" "$stage/"
  tar -C "$OUT" --owner=0 --group=0 --numeric-owner --sort=name -czf "$OUT/$name.tar.gz" "$name"
  rm -rf "$stage"
  echo "built dist/$name.tar.gz"
done
(cd "$OUT" && sha256sum ./*.tar.gz | sed 's| \./| |' >SHA256SUMS)
cat "$OUT/SHA256SUMS"

if [[ $VERSION =~ ^v([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
  semver=${BASH_REMATCH[1]}
  plugin="$ROOT/plugin/sar1k.omaremote"
  sum() { awk -v f="omaremote-$VERSION-linux-$1.tar.gz" '$2 == f { print $1 }' "$OUT/SHA256SUMS"; }
  x86=$(sum x86_64)
  arm=$(sum aarch64)
  [[ $x86 =~ ^[0-9a-f]{64}$ && $arm =~ ^[0-9a-f]{64}$ ]] || { echo "missing sums" >&2; exit 1; }
  sed -i -e "s/^version=.*/version=$VERSION/" -e "s/^sha256_x86_64=.*/sha256_x86_64=$x86/" \
    -e "s/^sha256_aarch64=.*/sha256_aarch64=$arm/" "$plugin/install-service.sh"
  sed -i "s/^var SERVICE_VERSION = .*/var SERVICE_VERSION = \"$semver\"/" "$plugin/Model.js"
  echo "pinned the widget's installer to $VERSION: commit it, then make plugin-repo"
fi
