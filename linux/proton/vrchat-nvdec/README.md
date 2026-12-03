# NVDEC video decoding in VRChat

**Status 2026-11-27: in use.** In VRChat's launch options since 2026-11-27; works in game (desktop mode, H.264 and VP9 restream; `nvidia-smi dmon` shows `dec` above 0, both plugins in VRChat's maps). The SABR restream default went up to 2160p the same day.

VRChat's video players decode through Wine's Media Foundation, which builds a GStreamer pipeline from the GStreamer that ships with Proton. `proton-cachyos-slr` bundles GStreamer 1.28.2 with no `nvcodec` plugin, so every video was decoded on the CPU (`avdec_h264`, `avdec_vp9`, `dav1ddec`).

## Why the plain nvcodec plugin broke AVPro

Adding the host's `libgstnvcodec.so` with `GST_PLUGIN_PATH` made AVPro fail with "codec not supported" on every URL. Reproduced outside the game with `mfdecode.exe` (below): opening an HLS URL failed with `0xc00d36bb`, while a local MP4 file played.

- URLs go through winegstreamer's media source, which runs `decodebin` and links the decoded pad to `videoconvert ! videoflip ! ...` (Proton's `wg_parser.c`). Files use a different path (decoder MFT, `wg_transform.c`), which worked.
- `nvh264dec`/`nvvp9dec` first negotiate system memory, then renegotiate on the first frame. GStreamer 1.28's `videoconvert` passes the `memory:CUDAMemory` caps feature through, so the decoder switches to CUDA memory, `videoflip` refuses those caps, and the source fails to open.
- A rank override can't fix this, and neither can any env var.

## The fix: vrcnvdec

`vrcnvdec.c` is a small GStreamer plugin. For each NVDEC video decoder (H.264, H.265, VP9, AV1, VP8) it registers `vrc<name>` (e.g. `vrcnvh264dec`): a bin of `<name> ! capsfilter caps=video/x-raw`, which keeps the output in system memory. It takes rank PRIMARY+10 and drops the bare decoders to NONE.

- Inside a `decodebin` it also raises that decodebin's queue byte limit from 2 MB to 64 MB (the 5 s time limit stays). Without this, 4K60 froze after ~13 s (fixed 2026-11-27): 2 MB is only ~0.3 s of 4K60 VP9, Media Engine wants audio further ahead than that, so the video queue filled, the demuxer blocked and audio ran dry. CPU decoders hide this because they hold several frames themselves; NVDEC passes frames straight on. Seen in the log as `multiqueue ... queue_0 ... bytes 2150252/2097152` (full) next to an empty `queue_1`.
- nvcodec is **not** on `GST_PLUGIN_PATH`. vrcnvdec loads it from `../lib/libgstnvcodec.so` next to its own folder (or `$VRC_NVDEC_NVCODEC`).
- Fallback: if nvcodec can't load or finds no CUDA device, vrcnvdec registers nothing and the CPU decoders run as before (tested with `VRC_NVDEC_NVCODEC=/nonexistent.so`). If an NVDEC decoder fails to open on a URL, `decodebin` tries the next decoder. On the file path (`wg_transform`) there is no such fallback.
- Install: the app's Proton fixes card → Guided fixes… → NVDEC (lists what's missing: NVIDIA driver, the host's nvcodec, a C compiler, GStreamer headers), or `./install.sh`. Both build the plugin and copy the host's nvcodec. Layout:
  - `~/.local/share/vrchat-nvdec/gstreamer-1.0/libgstvrcnvdec.so`, on the path
  - `~/.local/share/vrchat-nvdec/lib/libgstnvcodec.so`, not on the path

VRChat launch options (both plugin folders joined with `:`; `avdec_vp9:257` instead of `:MAX` so NVDEC outranks it, while FFmpeg's VP9 decoder still beats libvpx `vp9dec` (256) when NVDEC is unavailable):

    GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 GST_PLUGIN_PATH=/home/you/.local/share/vrchat-gst-rtsp/gstreamer-1.0:/home/you/.local/share/vrchat-nvdec/gstreamer-1.0

Off: put back `GST_PLUGIN_FEATURE_RANK=avdec_vp9:MAX GST_PLUGIN_PATH=/home/you/.local/share/vrchat-gst-rtsp/gstreamer-1.0`. Delete `~/.local/share/vrchat-nvdec/` to clean up.

## Tested 2026-11-27 (outside the game, then in game)

`scripts/vrvr-check.py mf` plays local 30 s HLS streams (fMP4 + Opus, like our SABR restream) through Proton's Media Foundation source reader (`check/mfdecode.c`) in a throwaway prefix. CPU time per 1800 frames, of which about 4 to 5 s is Proton starting up:

| Stream | CPU decoder | NVDEC (vrcnvdec) |
|---|---|---|
| H.264 1080p60 | 19.3 s (`avdec_h264`) | 7.4 s |
| VP9 1440p60 | 30.1 s (`avdec_vp9`) | 10.1 s |
| AV1 1440p60 | 21.6 s (`dav1ddec`) | 10.1 s |

The program reads frames as fast as it can, so these are totals for the same work, not real-time loads.

The source reader doesn't catch timing problems such as the 4K freeze. `vrvr-check.py mf --engine URL` plays a URL for 40 s through Media Engine like AVPro does (`check/mfengine.c`); use a live SABR session's `index.m3u8` so it costs no YouTube lookup. 4K60 VP9 (`LXb3EKWsInQ`): froze at 13.1 s before the queue fix, 38.7 s of 40 played without a stall after it. With the CPU decoder it played through as well. The local ffmpeg test streams don't start in Media Engine even on the CPU (not investigated), so test it with a real stream.

Does nothing on GE-Proton11: GE 11 has no GStreamer, and Media Foundation decodes through `winedmo.so` with FFmpeg on the CPU.

## Open issue: one silent CPU fallback (2026-11-27)

Once, VRChat decoded 4K60 VP9 on the CPU (FFmpeg `av:vp9` threads, NVDEC at 2%) with everything set up right: both plugins loaded, a CUDA context in VRChat, the registry entry correct. That was the first start after reinstalling the plugin. The next start used NVDEC with the same settings, and a test run right after a registry rebuild used NVDEC too, so the cause is unknown. Playback was fine either way, since the CPU decoder handles 4K60.

**Caught again 2026-11-27 04:29, with the status log:** three `(null): FAILED: could not create nvvp9dec or capsfilter` lines from one VRChat process (pid 3810139). After a VRChat restart: `vrcnvdec_nvvp9dec0: started` (pid 3820804). So the wrapper's own instance init failed: `gst_element_factory_make("nvvp9dec")` returned NULL while nvcodec had loaded.

- **Pattern:** both failures were on the first VRChat start after `install.sh` (03:51 and 04:20 installs). That start rebuilds the GStreamer registry inside VRChat (Proton has no `gst-plugin-scanner`, so the scan runs in-process). The next start, from the cached registry, works.
- **Likely cause (not verified):** during that scan, vrcnvdec's `plugin_init` loads nvcodec with `gst_plugin_load_file`. nvcodec isn't in a scanned folder, so at the end of the scan GStreamer drops it from the registry as a stale plugin, along with its features. Creating `nvvp9dec` by name then fails until the next process start. My test runs didn't reproduce it, possibly because they never hit exactly this scan order.
- **Workaround:** restart VRChat once after reinstalling the plugin or after a driver update (the registry also rebuilds when the driver changes, since the 04:20 build).
- **Fix ideas:** in `vrc_instance_init`, if the factory is missing, re-add nvcodec to the registry (`gst_registry_add_plugin`/`gst_plugin_load_file` again) and retry; or keep the `GstPlugin` returned by `load_nvcodec` and look its features up directly. Test by forcing a rescan (touch `libgstvrcnvdec.so`) and starting a Proton test that plays video in the same process.

To catch it next time, the wrapper logs one line per decoder start or failure to `~/.cache/vrcnvdec.log`, and `vrvr-check.py` warns when VRChat has CPU decoder threads while NVDEC is set up. If it happens again, get a log with `GST_DEBUG=2,vrcnvdec:6,nvdecoder:4,nvvp9dec:4,decodebin:4,GST_ELEMENT_FACTORY:4 GST_DEBUG_NO_COLOR=1 GST_DEBUG_FILE=/home/you/vrc-gst.log` in the launch options (remove it afterwards; it grows fast).

## Check while VRChat plays a video

    grep -c libgstnvcodec /proc/$(pgrep -f VRChat.exe | head -1)/maps   # >0: plugin loaded
    nvidia-smi dmon -s u -c 5                                           # "dec" column above 0
    tail -3 ~/.cache/vrcnvdec.log                                       # "started" per video, or FAILED
    scripts/vrvr-check.py                                          # warns on CPU decoder threads

## When it may break

- **Proton moves to another GStreamer series (1.30):** the nvcodec copy may fail to load, and VRChat falls back to CPU decoding. Update `gst-plugins-bad-libs` to the same series, rerun `install.sh`, then run `vrvr-check.py mf`.
- **NVIDIA driver update:** handled. The wrapper tells GStreamer to rebuild its plugin cache when `libcuda`/`libnvcuvid` change (`/run/host/usr/lib` in the Steam runtime). A scan that ran while CUDA was broken (driver updated, not yet rebooted) can't stick. After the reboot, check with `vrvr-check.py mf`.
- **Proton changes winegstreamer**, for example moving to `winedmo`/FFmpeg as GE-Proton 11 did: NVDEC silently stops being used. `vrvr-check.py` (CPU decoder threads warning) and the app's dashboard (Decoding: CPU) show it.
- **Silent CPU fallback** (open issue above): the video still plays, just on the CPU.
- **Reinstalling:** `install.sh` writes new files and renames them into place, so it's safe while VRChat runs (before 2026-11-27 it overwrote the loaded nvcodec copy in place). VRChat picks up the new build on its next start.
- **Host `gst-plugins-bad-libs` updates** don't affect the copy until `install.sh` is rerun.
- **The test tools** (`vrvr-check.py mf`) need host Wine's `winegcc` and clang to build the test programs. The test prefix is `~/.cache/vrvr-check/pfx` (~400 MB, safe to delete).
