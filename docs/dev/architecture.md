# Architecture

How VR Video Resolver works and where everything lives. For building and testing see [CONTRIBUTING.md](../../CONTRIBUTING.md); for using it, the app's help pages in [dash/help/](../../dash/help/).

## Overview

VRChat's video players ask `Tools/yt-dlp.exe` for a playable link. The app replaces that exe with a small **stub** that asks a local **proxy** instead. The proxy:

- **restreams YouTube** (quality Auto, AVPro players) from its SABR stream as a seekable VOD HLS playlist of interleaved fMP4 fragments (VP9/H.264 + Opus, up to 2160p), at the player's resolution. Proton's media stack (winegstreamer) plays it smoothly, unlike YouTube's own MPEG-TS HLS. One `vrvr-sabr-worker.py` process per video runs yt-dlp's SABR client as a library.
- falls back to **YouTube's own HLS** (up to 1080p) when the restream fails or with quality HLS only, relayed through the proxy with 90 s of read-ahead and duplicate requests for slow segments, then to **progressive MP4** (usually 360p).
- **resolves YouTube** with yt-dlp nightly and a PO token server (bgutil), anonymously unless [cookies](#youtube-cookies) are on. Results are cached and only one lookup runs per URL at a time, so world players that retry in a loop don't trigger YouTube's rate limits.
- passes **other sites** through yt-dlp, or unchanged when the link already points at media (Dropbox share links to a media file get `raw=1`, so they answer with the file).

The **app** (`cmd/vrvr`) is the front end: the dashboard (`dash/`) in a window, plus setup and repair. On Linux the work is done by systemd user units that keep running without the window; on Windows the app runs the programs itself while it's open.

## Layout

| Path | What |
|---|---|
| `stub/` | Go stub built as VRChat's `Tools/yt-dlp.exe` (Windows binary; runs under Proton on Linux). Asks the proxy on 127.0.0.1:9698; when it doesn't answer it runs `yt-dlp-original.exe` (VRChat's own) from the same folder when present |
| `cmd/vrvr/` | The desktop app (Go): on Windows it installs and runs everything itself (dependencies, stub, supervisor); on Linux it is the window over the systemd units. Carries the stub and the Python scripts inside (`assets.go`) |
| `build.sh` | Builds the stub and the app (Windows and Linux) into `dist/`; the Linux window needs gcc and webkit2gtk-4.1 |
| `scripts/package-linux.sh`, `linux/package/` | Linux release tarball and its user README |
| `scripts/vrvr-proxy.py` | The proxy: resolver, HLS relay, SABR session manager (Python 3.11+, stdlib only, plus ffmpeg) |
| `scripts/vrvr-sabr-worker.py` | One process per restreamed video; runs yt-dlp's SABR client as a library |
| `scripts/vrvr-bgutil-patch.py` | Patches for the bgutil PO token server (homepage fetch, challenge throttle) |
| `scripts/vrvr-check.py`, `check/` | Setup checks, log signatures, Proton-side playback tests, in-game scenario checklist |
| `scripts/vrvr-sabr-probe.py` | Research tool for SABR (one lookup per run) |
| `dash/` | The dashboard (Go package): page, alerts, controls, report scrubber; see [dash/README.md](../../dash/README.md) |
| `dash/help/` | The app's help pages (Markdown, shown by its **Help** button) |
| `linux/systemd-user/` | User units: proxy, PO token server, stub watcher, daily dependency update (carried in the app and installed by its Set up) |
| `linux/desktop/` | Start menu entry for the app ("VR Video Resolver") and its icon |
| `linux/proton/` | Proton-only fixes: NVDEC hardware decoding inside winegstreamer (`vrchat-nvdec`), RTSP plugins (`vrchat-gst-rtsp`) |

## Quality settings

`<state>/quality`, read by the proxy on every lookup:

- `auto` (default): the restream at the player's cap (AVPro only), then HLS, then progressive MP4. The Unity player gets HLS/MP4. The old `sabr` value reads as `auto`.
- `hls`: no restream; HLS up to the player's cap (max 1080p), then MP4.
- `mp4`: always YouTube's combined 360p MP4, like VRChat's own yt-dlp.

`<state>/force-height` (`off`, `1440`, `2160`) raises the player's cap (USharpVideo asks for 720p, VideoTXL for 1080p) so the restream goes higher; only with `auto` on AVPro. The proxy's `resolve (...)` log line lists every attempt and shows `forced` and the raised `cap=` while it applies.

## Linux

### Set up / Repair

The app's **Settings & tools → Set up…**, or `vrvr setup [-yes]` (`setup_linux.go`), first lists what it will change, then does it on Apply. Everything goes into the home folder, no root:

- `~/.local/bin/vrvr` (the app copies itself there; the units call it) and the start menu entry with its icon (`~/.local/share/applications/`, `~/.local/share/icons/hicolor/scalable/apps/`)
- `~/.local/share/vrvr/app/`: the proxy, SABR worker and bgutil patch (carried inside the app)
- `~/.local/share/vrvr/data/deps/`: yt-dlp nightly and the SABR build (Python zipapps), deno, the bgutil PO token server built from its release source (a few hundred MB; checked against the releases' SHA-256 sums). `vrvr-update.timer` runs `vrvr update-deps` daily.
- `~/.config/systemd/user/`: the units in `linux/systemd-user/`, enabled and started, plus the drop-in `vrvr-stub-watch.path.d/vrchat.conf` (the path of VRChat's `yt-dlp.exe`)
- our stub as VRChat's `Tools/yt-dlp.exe`; VRChat's own is kept in `~/.local/share/vrvr/data/backup/` and next to the stub as `yt-dlp-original.exe`. `vrvr-stub-watch.path` runs `vrvr reapply-stub` when VRChat restores its own. The wanted resolver (the Resolver switch) is in `~/.local/share/vrvr/state/resolver`.
- `~/.local/state/vrvr/`: the switches' settings, `app.log`, `update-check.json`, test results. `~/.cache/vrvr/sabr/`: restream media (capped at 5 GB).

Repair is the same button once installed: it compares everything with what the app carries and fixes what differs (a new build, a deleted file, a unit stopped or disabled by hand, VRChat moved to another library). Restarting the proxy and token server is part of the list when their files change.

VRChat's folder is found through Steam's `steamapps/libraryfolders.vdf` (its Proton prefix, `compatdata/438100`, in whichever library has VRChat). `VRCHAT_DIR=<.../AppData/LocalLow/VRChat/VRChat>` overrides it for the app and `vrvr-check.py`; for the stub watcher too, put it in `~/.config/environment.d/vrchat.conf` and log in again.

**Other resolvers:** this replaces other programs that put their own stub in VRChat's Tools folder; running one side by side isn't supported. While such a program runs, the app leaves `yt-dlp.exe` alone and raises an alert (`otherResolvers` in `cmd/vrvr/stub.go`).

**From an older install** (named `vrc-video-resolver` before December 2026, or the manual setup before that): Repair lists it as its first step and, on Apply, stops and removes the old units (`vrcvc-proxy`, `vrc-pot`, `vrc-stub-watch`, `vrc-resolver-update`), moves `~/.local/share/vrc-video-resolver/{data,state}` to `~/.local/share/vrvr/` (no new download), moves the settings and logs from `~/.local/state/vrcvc-proxy` and `~/.local/state/vrc-video-resolver` to `~/.local/state/vrvr`, and removes the old app, its start menu entry and icon. What remains (the old folder's `app/`, `~/.cache/vrcvc-proxy`, the manual setup's scripts) is listed, not deleted. The older stub is recognised as ours and replaced.

### Proton fixes

Optional; without them videos play, decoded on the CPU. The Proton fixes card checks the Proton version for VRChat (Steam's `config/config.vdf`), the vrcnvdec and RTSP plugin files, VRChat's launch options as Steam has them (`userdata/*/config/localconfig.vdf`) for both plugin folders and `avdec_vp9:257`, whether the running game got the same `GST_*` values (`/proc/<pid>/environ`), and the H.264 unlock (`STEAMVIDEOTOKEN` in the game's environment).

**Guided fixes…** (`dash/proton_fix_linux.go`) walks through them, each with what it needs, no root: proton-cachyos-slr for VRChat (guidance), NVDEC decoding (builds `vrcnvdec` with the host's compiler: needs an NVIDIA driver, the host's GStreamer nvcodec, gcc and the GStreamer headers; a `vrcnvdec.sha256` next to it tells an outdated build from the app's source, shown as Update), GPU colour conversion (a switch: the file `gl-convert` in the plugin's folder makes vrcnvdec replace Proton's CPU `videoconvert` with an OpenGL one in VRChat), RTSP plugins (copied from an installed Proton-RTSP), the launch options line (merged into the current one, to paste into Steam: Steam rewrites its config while it runs), and Steam's H.264 unlock (`steam://unlockh264/`). By hand: `linux/proton/*/install.sh` and [linux/proton/vrchat-nvdec/README.md](../../linux/proton/vrchat-nvdec/README.md).

### The Linux app

"VR Video Resolver" in the start menu opens `~/.local/bin/vrvr`: the dashboard in a WebKitGTK window over the systemd units. It runs nothing itself, so videos play whether or not it is open.

- **Services card:** the four user units with state and Start/Stop/Restart (`systemctl --user`, no root). Versions come from `data/deps/versions.json`.
- **Settings & tools** (top right): check for app updates, restart, update components (`systemctl --user start vrvr-update.service`), Repair, Remove, Report a problem.
- **Help:** `dash/help/*.md`, embedded; the page drops the other platform's parts, marked `<!-- only linux -->` … `<!-- end -->`.
- One instance: launching it again brings the open window forward (the second launch POSTs `focus` to 127.0.0.1:9721). The page samples (nvidia-smi, `/proc`) only while the app is open.
- `vrvr -browser` serves the same page on http://127.0.0.1:9721; it does this by itself when it can't open a window. A blank window: `WEBKIT_DISABLE_DMABUF_RENDERER=1 vrvr` (a known WebKitGTK problem with some GPU drivers).
- `-standalone` makes it run the programs itself like the Windows app (tests; see [CONTRIBUTING.md](../../CONTRIBUTING.md)).

### Remove

**Settings & tools → Remove…**, or `vrvr remove [-yes]` (`remove_linux.go`), mirrors Set up: it lists what it deletes, then on a second click puts VRChat's own `yt-dlp.exe` back (while its saved copy still exists), stops, disables and deletes the units, deletes `~/.local/share/vrvr` (with the window's own WebKit data), `~/.local/state/vrvr`, `~/.cache/vrvr`, the start menu entry, icon and `~/.local/bin/vrvr`. The window stays open until closed; whatever it wrote meanwhile is deleted when it closes (`finishRemove`). Left alone, only listed: the Proton fixes (VRChat's launch options point at them) and an older install's leftovers. By hand: see [linux/package/README.md](../../linux/package/README.md#turn-it-off-or-remove-it).

## Windows

`vrvr.exe` is one file; while it runs (closing the window stops everything):

1. First start: downloads its components into `%LOCALAPPDATA%\vrvr\data\deps` (about 200 MB download, ~500 MB on disk): Python 3.14 (embeddable, pinned by hash), yt-dlp nightly and the SABR build (Python zipapps), deno, ffmpeg (BtbN LGPL build), Mozilla's CA bundle, and the bgutil PO token server built from its source release with deno, then patched. Every download is checked against its published SHA-256 (bgutil's source archive has none; it is pinned to the release tag). yt-dlp, the SABR build and bgutil are checked for updates once a day.
2. Puts our stub in `%USERPROFILE%\AppData\LocalLow\VRChat\VRChat\Tools\yt-dlp.exe`, after saving VRChat's own to `data\backup\vrchat-yt-dlp.exe` and next to the stub as `yt-dlp-original.exe`. It checks every 5 s and puts ours back when VRChat restores its own.
3. Runs the proxy (`python.exe -I vrvr-proxy.py`, on 127.0.0.1:9698 and [::1]:9698) and the token server (`deno run ... src/main.ts`, 127.0.0.1:4416), restarting them if they exit. The app sits in a Windows job object, so they end with it even if it crashes.
4. Shows the dashboard in a WebView2 window. `vrvr.exe -browser` uses the browser instead (http://127.0.0.1:9720). Windows has no Proton, so the Decoding and VRChat CPU parts are hidden.
5. On exit, VRChat's own `yt-dlp.exe` goes back. After a crash our stub stays, and runs `yt-dlp-original.exe` itself when the proxy doesn't answer, so videos still play (at VRChat's usual 360p).

**Where things are:** `%LOCALAPPDATA%\vrvr\`: `app\` (the scripts, rewritten at each start), `data\deps\`, `data\backup\`, `state\` (the switches' settings), `cache\sabr\` (restream media, emptied at each start), `logs\` (`app.log`, `proxy.log`, `pot.log`, rotated at 10 MB).

## YouTube cookies

`<state>/cookies` (Linux `~/.local/state/vrvr/cookies`, Windows `%LOCALAPPDATA%\vrvr\state\cookies`): `off` (default) or `firefox`, read by the proxy on every lookup.

- **firefox:** yt-dlp reads the youtube.com cookies of the default Firefox profile (`profiles.ini`'s `[Install…]` default) on each lookup. When YouTube limits the account, lookups go without cookies for an hour (`cookies-off-until` in the state folder). The restream runs without cookies and retries once with them after YouTube's sign-in check or rejected tokens. Chrome and Edge cookies can't be read on Windows (app-bound encryption).
- By hand: any yt-dlp `--cookies-from-browser` value in the file (the page shows it as custom); the proxy's `--cookies` option overrides the file.

## App updates

Notify only: the app never downloads or installs a new version itself. It lists the repo's releases (`https://api.github.com/repos/dark-swordsman/vrvr/releases`, pre-releases included while the app is one; `cmd/vrvr/updates.go`) at most once a day: while the app is open, and on Linux also from `vrvr-update.timer`, which shows a desktop notification once per new version. The last result is in `<state>/update-check.json`; delete it to check again on the next start.

## Web requests

Every host the app and the programs it runs can contact, when and why, is in [dash/help/network.md](../../dash/help/network.md). There is no telemetry. deno's own update check is turned off (`DENO_NO_UPDATE_CHECK=1`: set by the app for what it starts, by the proxy for yt-dlp, and in `vrvr-pot.service`).

## Bug reports

**Report a problem…** builds a report (versions, system, services, alerts, the last hour of the logs) scrubbed of personal data by `dash/report.go` (`Scrub`, tested in `report_test.go`), shown for review, then saved to a file and/or opened as a pre-filled GitHub issue (cut to stay under ~7.5 KB; the file is attached by hand).
