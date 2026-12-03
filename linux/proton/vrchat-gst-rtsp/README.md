# RTSP for VRChat on proton-cachyos-slr

`proton-cachyos-slr`'s Wine registers the `rtsp:` scheme and its GStreamer bundles `libgstrtsp/rtp/sdp-1.0`, but it ships without the `rtsp`, `rtp` and `rtpmanager` plugins, so RTSP streams fail. `install.sh` copies those three from Proton-RTSP (GStreamer 1.22 plugins; they load in the bundled 1.28.2).

- Install: the app's Proton fixes card → Guided fixes… → RTSP, or `./install.sh` (copies from an installed Proton-RTSP to `~/.local/share/vrchat-gst-rtsp/gstreamer-1.0`)
- VRChat launch options: `GST_PLUGIN_PATH=$HOME/.local/share/vrchat-gst-rtsp/gstreamer-1.0` written out as an absolute path (Guided fixes… gives the full line)
- Off: remove it from the launch options; delete `~/.local/share/vrchat-gst-rtsp/` to clean up.

Tested 2026-11-27 in Steam Linux Runtime 4 with Proton's GStreamer: `rtspsrc`, `rtpbin` and the RTP depayloaders register; `uridecodebin rtsp://...` reaches the connect step; `decodebin` on a VP9 1440p file still picks `vp9dec` (these plugins are only used for rtsp:// URLs and RTP caps). Not yet tested in VRChat against a real RTSP stream.

Default ranks in this GStreamer (for frame-pacing tests with `GST_PLUGIN_FEATURE_RANK`): hlsdemux2 257 (used) over hlsdemux 256; vp9dec (libvpx) 256 over avdec_vp9 (FFmpeg) 64.

Current VRChat launch options also carry `GST_PLUGIN_FEATURE_RANK=avdec_vp9:MAX` (smooth VP9 1440p; see README.md).
