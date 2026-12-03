#!/usr/bin/env bash
# Builds into dist/:
#   vrvr.exe   the Windows app (window via WebView2; embeds the stub and the scripts)
#   vrvr       the same app for Linux (window via WebKitGTK): sets up and controls
#                            the systemd units, or with -standalone runs the programs itself (tests)
#   yt-dlp.exe               the stub on its own (the app carries it; for tests)
# Needs Go; the Linux app also needs a C compiler and webkit2gtk-4.1 (+ gtk3) development files
# (cgo, for its window). Everything else is built with CGO_ENABLED=0. Without webkit2gtk-4.1
# the Linux app is built cgo-free and shows the page in the browser instead.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
mkdir -p dist
export CGO_ENABLED=0
(cd stub && GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o yt-dlp.exe .)
cp stub/yt-dlp.exe dist/
GOOS=windows GOARCH=amd64 go build -trimpath -tags desktop,production -ldflags "-s -w -H windowsgui" \
    -o dist/vrvr.exe ./cmd/vrvr
if pkg-config --exists webkit2gtk-4.1 gtk+-3.0 && command -v cc >/dev/null; then
    CGO_ENABLED=1 go build -trimpath -tags desktop,production,webkit2_41 -ldflags "-s -w" \
        -o dist/vrvr ./cmd/vrvr
else
    echo "webkit2gtk-4.1 or a C compiler missing: Linux app without a window (browser only)" >&2
    go build -trimpath -ldflags "-s -w" -o dist/vrvr ./cmd/vrvr
fi
ls -l dist
