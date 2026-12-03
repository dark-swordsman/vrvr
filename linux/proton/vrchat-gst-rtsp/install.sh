#!/bin/bash
# Adds RTSP support to proton-cachyos-slr's GStreamer for VRChat: its Wine accepts rtsp: URLs and it bundles
# libgstrtsp/rtp/sdp-1.0, but lacks the rtsp, rtp and rtpmanager plugins. Copies them from Proton-RTSP.
# VRChat launch option: GST_PLUGIN_PATH=$HOME/.local/share/vrchat-gst-rtsp/gstreamer-1.0
set -euo pipefail
# The app does the same from the Proton fixes card (Guided fixes…); this script is the manual way.
SRC=$(ls -d "$HOME"/.local/share/Steam/compatibilitytools.d/*[Rr][Tt][Ss][Pp]*/files/lib/x86_64-linux-gnu/gstreamer-1.0 \
    /usr/share/steam/compatibilitytools.d/*[Rr][Tt][Ss][Pp]*/files/lib/x86_64-linux-gnu/gstreamer-1.0 2>/dev/null | head -1)
[ -n "$SRC" ] || { echo "no Proton-RTSP in compatibilitytools.d to copy the plugins from" >&2; exit 1; }
DEST=$HOME/.local/share/vrchat-gst-rtsp/gstreamer-1.0
mkdir -p "$DEST"
for p in rtsp rtp rtpmanager; do cp -f "$SRC/libgst$p.so" "$DEST/"; done
ls -l "$DEST"
