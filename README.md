<h1 align="center">VR Video Resolver (vrvr)</h1>

<p align="center">
  <a href="https://github.com/dark-swordsman/vrvr/releases"><img src="https://img.shields.io/github/v/release/dark-swordsman/vrvr?include_prereleases&label=version" alt="Version"></a>
  <a href="https://ko-fi.com/darkswordsman"><img src="https://img.shields.io/badge/Ko--fi-Support-FF5E5B?logo=kofi&logoColor=white" alt="Ko-fi"></a>
  <a href="https://www.patreon.com/cw/darksw"><img src="https://img.shields.io/badge/Patreon-Support-F96854?logo=patreon&logoColor=white" alt="Patreon"></a>
</p>

> [!WARNING]
> This is AI slop. Use at your own risk.

> [!NOTE]
> **Alpha.** An early test build, shared for testing: expect things to break, and expect it to change. It has been in daily use on Linux. The Windows app has been tested in a Windows 10 VM and is used by a few testers, but in-game playback on Windows is still only lightly tested. If something goes wrong: the app's **Report a problem…** button, or an issue on this repo. VRChat's own `yt-dlp.exe` goes back when you turn it off (Linux: Resolver → VRChat's own, or Remove…; Windows: close the app).

YouTube (and other) video links for VRChat's video players, resolved and served locally. It replaces VRChat's `Tools/yt-dlp.exe` with a small stub that asks a local proxy for the link. The proxy:

- **resolves YouTube** with yt-dlp nightly and a PO token server, anonymously unless you turn on [cookies](#youtube-cookies), with a 360p MP4 fallback. Results are cached and only one lookup runs per URL at a time, so world players that retry in a loop don't trigger YouTube's rate limits;
- **restreams** YouTube's SABR stream (by default at any resolution, falling back to YouTube's HLS and then 360p MP4) as a seekable VOD HLS playlist that VRChat's AVPro player can open (VP9/H.264 + Opus fMP4, up to 2160p);
- **relays YouTube's own HLS** (up to 1080p) with 90 s of read-ahead and duplicate requests for slow segments;
- ships a **dashboard** (`dash/`) with quality switches, now-playing info, alerts and playback events.

**Status:** works on Linux (VRChat under Proton), where it has been in daily use since November 2026; the desktop app sets it up and shows it ([Linux setup](#linux-setup), [Linux app](#linux-app)). A **Windows desktop app** (one exe that installs and runs everything) has been tested under Wine and in a Windows 10 VM and is used by testers on Windows: see [Windows app](#windows-app-preview).

<img width="1080" height="1305" alt="image" src="https://github.com/user-attachments/assets/a869d782-d9a6-418d-91e1-478aec717035" />

## Layout

| Path | What |
|---|---|
| `stub/` | Go stub built as VRChat's `Tools/yt-dlp.exe` (Windows binary; runs under Proton on Linux). Asks the proxy on 127.0.0.1:9698; when it doesn't answer it runs `yt-dlp-original.exe` (VRChat's own) from the same folder when present |
| `cmd/vrvr/` | The desktop app (Go): on Windows it installs and runs everything itself (dependencies, stub, supervisor); on Linux it is the window over the systemd units (Services and Proton fixes cards). Carries the stub and the Python scripts inside (`assets.go`) |
| `build.sh` | Builds the stub and the app (Windows and Linux) into `dist/`; the Linux window needs gcc and webkit2gtk-4.1 |
| `scripts/package-linux.sh`, `linux/package/` | Linux release tarball and its user README |
| `scripts/vrvr-proxy.py` | The proxy: resolver, HLS relay, SABR session manager (Python 3.11+, stdlib only, plus ffmpeg) |
| `scripts/vrvr-sabr-worker.py` | One process per restreamed video; runs yt-dlp's SABR client as a library |
| `scripts/vrvr-bgutil-patch.py` | Patch for bgutil's YouTube homepage fetch (oversized headers since 2026-12-01) |
| `scripts/vrvr-check.py`, `check/` | Setup checks, log signatures, Proton-side playback tests, in-game scenario checklist |
| `scripts/vrvr-sabr-probe.py` | Research tool for SABR (one lookup per run) |
| `dash/` | The dashboard (Go package, used by both programs above); see [dash/README.md](dash/README.md) |
| `dash/help/` | The app's help pages (Markdown, shown by its **Help** button): [what it does](dash/help/about.md), [setup](dash/help/setup.md), [troubleshooting](dash/help/troubleshooting.md), [web requests](dash/help/network.md) |
| `linux/systemd-user/` | User units: proxy, PO token server, stub watcher, daily dependency update (carried in the app and installed by its Set up) |
| `linux/desktop/` | Start menu entry for the app ("VR Video Resolver") and its icon |
| `linux/proton/` | Proton-only fixes: NVDEC hardware decoding inside winegstreamer (`vrchat-nvdec`), RTSP plugins (`vrchat-gst-rtsp`) |

## Linux setup

Needs: Python 3.11+ and ffmpeg (from the package manager), a systemd user session, and VRChat started once under Proton (`proton-cachyos-slr` for the Proton fixes). Building needs Go, plus gcc and webkit2gtk-4.1 for the app's window.

```sh
./build.sh
dist/vrvr               # the app: Services card → Set up… → Apply
dist/vrvr setup         # or on the command line: list what it would change
dist/vrvr setup -yes    # ...and make the changes
```

**Release tarball:** `scripts/package-linux.sh` builds `dist/vrvr-<version>-linux-x86_64.tar.gz` (+ `.sha256`): the app, [linux/package/README.md](linux/package/README.md) (the user guide for people who download it) and LICENSE. Unpack, run `./vrvr`, Set up; the app copies itself to `~/.local/bin`. It needs WebKitGTK 4.1 and GTK 3 to start.

**Set up / Repair** (the app's Services card, or `vrvr setup`; `setup_linux.go`) first lists what it will change, then does it on Apply. Everything goes into the home folder, no root:

- `~/.local/bin/vrvr` (the app copies itself there; the units call it) and the start menu entry with its icon (`~/.local/share/applications/`, `~/.local/share/icons/hicolor/scalable/apps/`)
- `~/.local/share/vrvr/app/`: the proxy, SABR worker and bgutil patch (carried inside the app)
- `~/.local/share/vrvr/data/deps/`: yt-dlp nightly and the SABR build (Python zipapps), deno, the bgutil PO token server built from its release source (a few hundred MB; checked against the releases' SHA-256 sums). `vrvr-update.timer` runs `vrvr update-deps` daily.
- `~/.config/systemd/user/`: the units in `linux/systemd-user/`, enabled and started, plus the drop-in `vrvr-stub-watch.path.d/vrchat.conf` (the path of VRChat's `yt-dlp.exe`)
- our stub as VRChat's `Tools/yt-dlp.exe`; VRChat's own is kept in `~/.local/share/vrvr/data/backup/` and next to the stub as `yt-dlp-original.exe`. `vrvr-stub-watch.path` runs `vrvr reapply-stub` when VRChat restores its own. The wanted resolver (the page's Resolver switch) is in `~/.local/share/vrvr/state/resolver`.

Repair is the same button once installed: it compares everything with what the app carries and fixes what differs (after building a new version, a deleted file, a unit stopped or disabled by hand, VRChat moved to another library). Restarting the proxy and token server is part of the list when their files change.

VRChat's folder is found through Steam's `steamapps/libraryfolders.vdf` (its Proton prefix, `compatdata/438100`, in whichever library has VRChat). `VRCHAT_DIR=<.../AppData/LocalLow/VRChat/VRChat>` overrides it for the app and `vrvr-check.py`; for the stub watcher too, put it in `~/.config/environment.d/vrchat.conf` and log in again.

**Other resolvers:** this replaces other programs that put their own stub in VRChat's Tools folder; running one side by side isn't supported. While such a program runs, the app leaves `yt-dlp.exe` alone and raises an alert: close it, then Repair.

**Proton fixes** (optional; without them videos play, decoded on the CPU): the app's Proton fixes card → **Guided fixes…** walks through them in order, each with what it needs and its own button, no root: proton-cachyos-slr for VRChat (guidance), NVDEC decoding (builds `vrcnvdec` with the host's compiler: needs an NVIDIA driver, the host's GStreamer nvcodec, gcc and the GStreamer headers; it names the packages), RTSP plugins (copied from an installed Proton-RTSP; rarely needed), the launch options line (merged into your current one, to paste into Steam: Steam rewrites its config while it runs), and Steam's H.264 unlock (`steam://unlockh264/`). By hand: `linux/proton/*/install.sh` and [linux/proton/vrchat-nvdec/README.md](linux/proton/vrchat-nvdec/README.md).

After editing the proxy, worker or dashboard: `./build.sh`, close the app, `dist/vrvr setup -yes` (copies the new app and scripts, restarts the services).

**Is it working?** `vrvr setup` lists every step as `[ok]`; `scripts/vrvr-check.py` (add `sabr` for a real restream test); the dashboard's Alerts; `journalctl --user -u vrvr-proxy | grep -E 'resolve|sabr'`.

**Off:** the Resolver switch on VRChat's own puts VRChat's `yt-dlp.exe` back; `systemctl --user disable --now vrvr-proxy vrvr-pot vrvr-stub-watch.path vrvr-update.timer` stops the rest.

**Remove** (the Services card's **Remove…**, or `vrvr remove` to list and `vrvr remove -yes`; `remove_linux.go`) mirrors Set up: it lists what it deletes, then on a second click puts VRChat's own `yt-dlp.exe` back (while its saved copy still exists), stops, disables and deletes the units, deletes `~/.local/share/vrvr` (with the window's own WebKit data), `~/.local/state/vrvr`, `~/.cache/vrvr`, the start menu entry, icon and `~/.local/bin/vrvr`. The window stays open until you close it; whatever it wrote meanwhile is deleted when it closes. Left alone, only listed: the Proton fixes (VRChat's launch options point at them) and an older install's leftovers. By hand: switch the Resolver to VRChat's own first, then disable the units as above and delete `~/.config/systemd/user/{vrvr-proxy,vrvr-pot,vrvr-update,vrvr-stub-watch}.*` (with the `.d` folders), `~/.local/share/vrvr`, `~/.local/bin/vrvr`, the `.desktop` file and icon, and `~/.local/state/vrvr`, `~/.cache/vrvr`.

**From an older install** (named `vrc-video-resolver` before December 2026, or the manual setup before that): Repair lists it as its first step and, on Apply, stops and removes the old units (`vrcvc-proxy`, `vrc-pot`, `vrc-stub-watch`, `vrc-resolver-update`), moves `~/.local/share/vrc-video-resolver/{data,state}` to `~/.local/share/vrvr/` (no new download), moves the settings and logs from `~/.local/state/vrcvc-proxy` and `~/.local/state/vrc-video-resolver` to `~/.local/state/vrvr`, and removes the old app, its start menu entry and icon. What remains (the old folder's `app/`, `~/.cache/vrcvc-proxy`, the manual setup's scripts) is listed, not deleted. The stub of the older install is recognised as ours and replaced.

## YouTube cookies

Off by default. The page's **YouTube cookies** switch (`<state>/cookies`: `off` or `firefox`; Linux `~/.local/state/vrvr/cookies`, Windows `%LOCALAPPDATA%\vrvr\state\cookies`) turns them on; the proxy reads it on every lookup, so it applies from the next video.

- **Off:** lookups are anonymous. Most videos play; YouTube asks for sign-in on some (age-restricted, "confirm you're not a bot") and rate-limits sooner.
- **From Firefox:** yt-dlp reads the youtube.com cookies of the default Firefox profile (`profiles.ini`'s `[Install…]` default) on each lookup, so YouTube sees your signed-in account. They stay on the machine and go only to YouTube. YouTube may limit or flag the account; when it does, lookups go without cookies for an hour (`cookies-off-until` in the state folder). Chrome and Edge cookies can't be read on Windows (app-bound encryption), so Firefox is the only choice offered.
- By hand: any yt-dlp `--cookies-from-browser` value in the file (the page shows it as custom); the proxy's `--cookies` option overrides the file.

## Web requests

Every host the app and the programs it runs can contact, when and why, is listed in [dash/help/network.md](dash/help/network.md) (also the app's Help → Web requests). Nothing goes to a server of ours; there is no telemetry. deno's own update check is turned off (`DENO_NO_UPDATE_CHECK=1`: set by the app for what it starts, by the proxy for yt-dlp, and in `vrvr-pot.service`).

## App updates

Notify only: the app never downloads or installs a new version itself. It asks GitHub's API for the latest release (`https://api.github.com/repos/dark-swordsman/vrvr/releases/latest`, nothing else is contacted for this) at most once a day: while the app is open, and on Linux also from `vrvr-update.timer`, which shows a desktop notification once per new version. **Check for app updates** (in **Settings & tools**, top right) asks at once. When a newer release exists the card says so, with **Open release page** (in your browser). To update: download it, run it, then Repair (Linux) or use it in place of the old exe (Windows). The last result is in `<state>/update-check.json` (Linux `~/.local/state/vrvr/`); delete it to check again on the next start.

## Linux app

"VR Video Resolver" in the start menu (Games) opens `~/.local/bin/vrvr`: the dashboard in its own window (WebKitGTK), over the systemd units above (installed by its Set up). It runs nothing itself, so videos play whether or not it is open, and closing it changes nothing.

- **Services card:** the four user units (`vrvr-proxy`, `vrvr-pot`, `vrvr-stub-watch.path`, `vrvr-update.timer`) with state and since, and Start/Stop/Restart buttons (`systemctl --user`, no root; Stop asks for a second click). "Update now" runs `systemctl --user start vrvr-update.service` and shows the result in the status line; versions come from `data/deps/versions.json`. "Set up…" (before installing) or "Repair…" opens the list of changes with an Apply button (see Linux setup).
- **Proton fixes card:** Proton version for VRChat (Steam's `config/config.vdf`), the vrcnvdec and RTSP plugin files, VRChat's launch options as Steam has them (`userdata/*/config/localconfig.vdf`) checked for both plugin folders and `avdec_vp9:257`, whether the running game got the same `GST_*` values (`/proc/<pid>/environ`), and the H.264 unlock (`STEAMVIDEOTOKEN` set in the game). "Guided fixes…" under it makes the fixes (Linux setup, Proton fixes).
- **Help** (top right): what it does, setup, troubleshooting and the list of web requests, from `dash/help/*.md` (embedded; the page drops the other platform's parts, marked `<!-- only linux -->` … `<!-- end -->`).
- One instance: launching it again brings the open window forward. The page samples (nvidia-smi, `/proc`) only while the app is open.
- **Browser instead:** `vrvr -browser` serves the same page on http://127.0.0.1:9721 (Ctrl+C to stop); it does this by itself when it can't open a window.
- **Install/update:** `./build.sh`, then Set up / Repair from `dist/vrvr` (close the installed app first). Building the window needs `gcc` and `webkit2gtk-4.1`; without them `build.sh` builds a browser-only app.
- **Report a problem…** (in **Settings & tools**, top right): a report (versions, system, services, alerts, the last hour of the logs) scrubbed of personal data by `dash/report.go` (`Scrub`, tested in `report_test.go`), shown for review, then **Save report file** (Downloads) and **Open GitHub issue** (a pre-filled `issues/new` link, cut to stay under ~7.5 KB; the file is attached by hand). See [troubleshooting](dash/help/troubleshooting.md#report-a-problem).
- **Remove…** (in **Settings & tools**, top right; shown once something is installed): see Linux setup, Remove. The app alone: delete `~/.local/bin/vrvr` (the update and stub watcher units call it), the `.desktop` file and the icon.
- **Is it working?** The window opens with the Services card filled in and live charts; `~/.local/state/vrvr/app.log` says `starting (systemd units)`.
- **If not:** start it from a terminal (`vrvr`) to see errors. A blank or white window: try `WEBKIT_DISABLE_DMABUF_RENDERER=1 vrvr` (a known WebKitGTK problem with some GPU drivers; not needed on the original machine), or use `-browser`. "already running" but no window: an app still holds 127.0.0.1:9721 (`ss -ltnp | grep 9721`).
- `-standalone` makes the Linux app run the programs itself like the Windows app (tests; see below).

## Windows app (preview)

`dist/vrvr.exe` from `./build.sh`. One file; run it, nothing to install. Close any other program that replaces VRChat's `yt-dlp.exe` first. Windows SmartScreen may warn the first time (unsigned): More info → Run anyway.

**What it does while it runs** (closing the window stops everything):

1. First start: downloads its components into `%LOCALAPPDATA%\vrvr\data\deps` (about 200 MB download, ~500 MB on disk): Python 3.14 (embeddable, pinned by hash), yt-dlp nightly and the yt-dlp SABR build (Python zipapps), deno, ffmpeg (BtbN LGPL build), and the bgutil PO token server built from its source release with deno, then patched (`scripts/vrvr-bgutil-patch.py`). Every download is checked against its published SHA-256 (bgutil's source archive has none; it is pinned to the release tag). yt-dlp, the SABR build and bgutil are checked for updates once a day; "Check for updates now" on the page does it at once.
2. Puts our stub in `%USERPROFILE%\AppData\LocalLow\VRChat\VRChat\Tools\yt-dlp.exe`, after saving VRChat's own copy to `data\backup\vrchat-yt-dlp.exe` and next to the stub as `yt-dlp-original.exe`. It checks every 5 s and puts ours back when VRChat restores its own (VRChat does that at start). The Resolver switch on the page swaps between ours and VRChat's own.
3. Runs the proxy (`python.exe -I vrvr-proxy.py`, on 127.0.0.1:9698 and [::1]:9698) and the token server (`deno run ... src/main.ts`, 127.0.0.1:4416), restarting them if they exit. The app sits in a Windows job object, so they end with it even if it crashes.
4. Shows the dashboard in its own window (WebView2, built into Windows 10 and 11). `vrvr.exe -browser` uses the browser instead (http://127.0.0.1:9720). Windows has no Proton, so the Decoding and VRChat CPU cards are hidden; the App card shows setup progress, the two programs, component versions, and buttons to update, restart and open the logs folder.
5. On exit, VRChat's own `yt-dlp.exe` goes back. After a crash our stub stays, and runs `yt-dlp-original.exe` itself when the app doesn't answer, so videos still play (at VRChat's usual 360p).

**Where things are:** `%LOCALAPPDATA%\vrvr\`: `app\` (the scripts, rewritten at each start), `data\deps\`, `data\backup\`, `state\` (quality, force resolution, wanted resolver; YouTube cookies setting), `cache\sabr\` (restream media, emptied at each start), `logs\` (`app.log`, `proxy.log`, `pot.log`, rotated at 10 MB).

**Cookies:** see [YouTube cookies](#youtube-cookies) (off by default).

**Is it working?** The App card says Running and both programs are running; the Alerts section is gray. In VRChat, a YouTube video above 1080p (with Force resolution 4K) shows "SABR restream" under Now playing.

**Remove it:** close the app (VRChat's own yt-dlp.exe goes back), delete `%LOCALAPPDATA%\vrvr`. If the app is gone but our stub is still in VRChat's Tools folder, delete `yt-dlp.exe` there; VRChat restores its own at the next start.

**Testing the Windows behaviour on Linux:** the Linux app normally controls the systemd units ([Linux app](#linux-app)). `-standalone` makes it run the programs itself like on Windows, keeping everything in `~/.local/share/vrvr-standalone`. Next to the systemd setup, keep it off the real ports and VRChat folder: `-standalone -proxy-port 9799 -pot-port 4417 -listen 127.0.0.1:9731 -vrchat-dir /tmp/fakevrc` (with `/tmp/fakevrc/Tools/yt-dlp.exe`). The Windows exe also runs under Wine with `-browser` (WebView2 doesn't), which is how it was tested: `wine dist/vrvr.exe -browser -base 'Z:\tmp\winhome' -vrchat-dir 'Z:\tmp\fakevrc' ...`, then the stub in the fake Tools folder with `VRVR_ENDPOINT=http://127.0.0.1:9798/api/getvideo`.

## Third-party pieces (downloaded, not included)

yt-dlp (Unlicense) and its SABR build, deno (MIT), bgutil-ytdlp-pot-provider (GPL-3.0; the app builds it from the release source and patches it locally with `scripts/vrvr-bgutil-patch.py`, which is GPL-3.0 too since it carries snippets of it; everything else here is MIT), ffmpeg (LGPL build on Windows), Python (PSF). The app downloads them on the user's machine; none are in this repo or in the exe. The app's window uses Wails (MIT). VRCVideoCacher (EllyVR) inspired the stub-and-proxy approach and its SABR comments recorded many of the AVPro lessons; no code is taken from it.

## License

MIT, see [LICENSE](LICENSE).
