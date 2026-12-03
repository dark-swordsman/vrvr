#!/usr/bin/env bash
# Builds the Linux release tarball: dist/vrvr-<version>-linux-x86_64.tar.gz with
# the app (window via WebKitGTK 4.1), README.md (linux/package/README.md) and LICENSE. The app
# carries everything else and installs it with its Set up.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")/.."
./build.sh >/dev/null
ldd dist/vrvr | grep libwebkit2gtk-4.1 >/dev/null ||
    { echo "dist/vrvr was built without its window (webkit2gtk-4.1 or gcc missing)" >&2; exit 1; }
VER=$(sed -n 's/^const version = "\(.*\)"/\1/p' cmd/vrvr/main.go)
NAME=vrvr-$VER-linux-x86_64
STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT
mkdir "$STAGE/$NAME"
install -m755 dist/vrvr "$STAGE/$NAME/"
install -m644 linux/package/README.md LICENSE "$STAGE/$NAME/"
tar -C "$STAGE" --owner=0 --group=0 -czf "dist/$NAME.tar.gz" "$NAME"
sha256sum "dist/$NAME.tar.gz" | sed 's| dist/| |' > "dist/$NAME.tar.gz.sha256"
ls -l "dist/$NAME.tar.gz"
cat "dist/$NAME.tar.gz.sha256"
