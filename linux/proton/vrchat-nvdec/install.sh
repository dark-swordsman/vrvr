#!/bin/bash
# Gives VRChat's Proton GStreamer NVDEC video decoding (H.264, H.265, VP9, AV1, VP8) through
# vrcnvdec, a wrapper that keeps the decoders' output in system memory (see README.md).
#   ~/.local/share/vrchat-nvdec/gstreamer-1.0/libgstvrcnvdec.so  <- on GST_PLUGIN_PATH
#   ~/.local/share/vrchat-nvdec/lib/libgstnvcodec.so             <- loaded by vrcnvdec, NOT on the path
# Copies, not symlinks: inside the Steam runtime container /usr/lib is the runtime's, not the host's.
# The app does the same from the Proton fixes card (Guided fixes…); this script is the manual way.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
BASE=$HOME/.local/share/vrchat-nvdec
mkdir -p "$BASE/gstreamer-1.0" "$BASE/lib"
rm -f "$BASE/gstreamer-1.0/libgstnvcodec.so"   # old layout: bare nvcodec on the path breaks AVPro
# Write new files next to the old ones and rename them into place: overwriting a .so that a
# running VRChat has mapped can crash it; a rename leaves the old file intact for that process.
NVCODEC=$(ls /usr/lib/gstreamer-1.0/libgstnvcodec.so /usr/lib/x86_64-linux-gnu/gstreamer-1.0/libgstnvcodec.so \
    /usr/lib64/gstreamer-1.0/libgstnvcodec.so 2>/dev/null | head -1 || true)
[ -n "$NVCODEC" ] || { echo "the host's GStreamer nvcodec plugin (gst-plugins-bad) is not installed" >&2; exit 1; }
cp "$NVCODEC" "$BASE/lib/.libgstnvcodec.so.new"
mv -f "$BASE/lib/.libgstnvcodec.so.new" "$BASE/lib/libgstnvcodec.so"
gcc -shared -fPIC -O2 -Wall -o "$BASE/gstreamer-1.0/.libgstvrcnvdec.so.new" "$HERE/vrcnvdec.c" \
    $(pkg-config --cflags --libs gstreamer-1.0)
mv -f "$BASE/gstreamer-1.0/.libgstvrcnvdec.so.new" "$BASE/gstreamer-1.0/libgstvrcnvdec.so"
echo "Installed vrcnvdec + nvcodec (GStreamer $(pkg-config --modversion gstreamer-1.0)) into $BASE"
echo "Launch options: GST_PLUGIN_PATH=$HOME/.local/share/vrchat-gst-rtsp/gstreamer-1.0:$BASE/gstreamer-1.0 (RTSP folder only if installed)"
echo "and GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 (not :MAX, which would outrank NVDEC)"
