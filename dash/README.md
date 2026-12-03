# The dashboard

The page the desktop app shows (package `dash`): live VRChat video playback stats, four switches (YouTube quality, force resolution, resolver, cookies), the Services card, alerts and logs. On Linux it's the app's window over the systemd units (start menu "VR Video Resolver", or `vrvr -browser` for http://127.0.0.1:9721); on Windows the app's window. How it fits together: [docs/dev/architecture.md](../docs/dev/architecture.md).

Switches (top of the page; `controls.go`), from the next video load:

- **YouTube quality:** writes `auto`, `hls` or `mp4` to `~/.local/state/vrvr/quality`, which `vrvr-proxy` reads on every lookup. Same effect by hand: `echo mp4 > ~/.local/state/vrvr/quality`. The old `sabr` (Restream) reads as `auto`, which now restreams first at any resolution. The ? beside each switch lists its options.
- **Force resolution:** writes `off`, `1440` or `2160` to `~/.local/state/vrvr/force-height`. Above *off*, the proxy treats the player's height cap (USharpVideo 720p, VideoTXL 1080p) as that height, so the restream goes up to 1440p or 4K (VP9) when the video has it. Only with quality Auto, and AVPro. By hand: `echo 1440 > ~/.local/state/vrvr/force-height`; off: `echo off > …` or delete the file. The journal's `resolve (...)` line shows `forced` and the raised `cap=` while it applies.
- **Resolver:** puts our stub or VRChat's own `yt-dlp.exe` in VRChat's Tools folder (the app's stub manager, `cmd/vrvr/stub.go`).
- Only the page itself can use them: `POST /api/control` needs the `X-Vrc-Dash: 1` header and a matching `Origin`, so other websites open in the browser can't flip them.

**Alerts** (top of the page; `alerts.go`): always shown, gray with "None" when nothing matches. Each alert is a known failure signature or an unexpected state, checked over the last 15 min, so it separates "something is broken" from the normal noise in Playback events. A colored left edge on the section means at least one warning (amber) or error (red).

- **error**, broken: YouTube rejecting PO tokens, vrvr-pot unable to fetch YouTube's homepage, restream gave up (out of worker restarts), worker crashed, a lookup returned no link, `vrvr-proxy`/`vrvr-pot` not running while the resolver is ours.
- **warn**, degraded or worth a look: restream stalled and restarted, 3+ failed segment requests (503) in 3 min, restream failed so HLS was used, fell back to 360p MP4, cookie account limited, decoding on the CPU, stub watcher off, the daily yt-dlp update failed, VRChat's video player logged errors (except the harmless ones every empty world player logs).
- **info**, expected: a setting chosen on this page (VRChat's own resolver, 360p MP4, force resolution ignored), or an error/warning that a later success in the same log cleared ("recovered HH:MM:SS").
- Each alert shows the newest matching log line, the count, and where to look. The rules are the `logRules` list and `stateAlerts()` in `alerts.go`; add a rule there and rebuild. The same checks by hand: `journalctl --user -u vrvr-proxy --since -15min` and `journalctl --user -u vrvr-pot --since -15min`.

Shows, every second for the last 2.5 minutes:

- **Now playing:** the newest video VRChat opened: resolution (AVPro's `Using playback path ... (WxH@...)` line in VRChat's log), frame rate and codec (the proxy journal's relay `opened: itag N (1080p60)` or SABR `ready:` line, or the itag of a direct link), source kind, player path and start time. Unity-player videos show the itag's nominal resolution.

- **Decoding:** NVDEC, CPU or none. It's CPU when VRChat has FFmpeg decoder threads (`av:vp9`, `av:h264`, ...), and NVDEC when `vrcnvdec` and `nvcodec` are loaded without them.
- **Charts:** GPU video decoder % and GPU load % (both from `nvidia-smi`), and VRChat CPU in cores (from `/proc/<pid>/stat`). Hover for exact values.
- **Settings in effect:** VRChat's `GST_*`/`SOUP_*`/`PROTON_USE_PIPEWIRE` environment (what the running game actually got), the resolver mode, and the `vrvr-proxy` command line.
- **Proton fixes** (Linux; `proton_linux.go`, `vdf.go`): Proton version, plugin files, Steam's launch options for VRChat, what the running game got, the H.264 unlock. Re-read every 10 s.
- **SABR sessions** in `~/.cache/vrvr/sabr/`: segments, size, last write.
- **Playback events** (last 30 min, newest first): `vrvr-proxy` journal lines about player waits (`served after`, `waited`), stalls, failed or 503 segments; and from VRChat's newest `output_log_*.txt` (last 2 MB) video-player errors and warnings, load starts, retries, and what each URL resolved to (relay, SABR, direct HLS, itag). Repeats are folded (×N).
- **Recent events:** the last 20 resolve/SABR lines from the `vrvr-proxy` journal and the last 8 lines of `~/.cache/vrcnvdec.log`.

**Report a problem…** (app card): `POST /api/report[?hide=1]` returns `{summary, full}`, built and scrubbed by `report.go` (`Report`, `Scrub`); the app's `/api/app` actions `report-save` and `report-issue` (cmd/vrvr/report.go) scrub again, then save the file or open the pre-filled GitHub issue.

**Help** (button top right, `#help/<page>`): the Markdown files in `help/` (embedded, served at `/help/<name>.md`), drawn by a small renderer in the page (headings, paragraphs, lists, tables, code, bold, links to other help pages; links elsewhere are shown, not followed). Parts for one platform sit between `<!-- only linux -->` (or `windows`) and `<!-- end -->`. The README links the same files, so edit them in one place.

Build: rebuild and reinstall the app (`./build.sh && install -m755 dist/vrvr ~/.local/bin/`, app closed). The page (`index.html`) is embedded in the binary, so rebuild after editing it.

Code: this folder is a Go package used by the desktop app (`cmd/vrvr`), which gives it its backend: on Windows (and Linux `-standalone`) the supervisor, with in-memory logs of the programs it runs and its stub manager; on Linux by default the `Systemd` host (`systemd_linux.go`: journald, systemctl) plus unit controls, the stub manager and Set up / Repair (`backend_systemd_linux.go`, `setup_linux.go`). OS-specific sampling is in `sample_linux.go` and `sample_windows.go`. On Windows the page hides the Proton-only cards (Decoding, VRChat CPU, vrcnvdec) and shows an App card. The App card (`app` in `/api/status`, only from the desktop app) is titled Services on Linux and lists the units with Start/Stop/Restart (`POST /api/app`). Set up / Repair and Remove share one box on that card: the plan (`setup-plan` / `remove-plan`), then the apply (`setup-apply` / `remove-apply`, Remove's button needs a second click within 4 s).
