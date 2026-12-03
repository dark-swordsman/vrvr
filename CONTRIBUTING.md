# Contributing

How to build, run and test VR Video Resolver. How it works and where everything lives: [docs/dev/architecture.md](docs/dev/architecture.md). Commit, issue and release rules: [AGENTS.md](AGENTS.md) (written for coding agents, but they apply to everyone).

## Requirements

- Go
- Linux window: gcc and webkit2gtk-4.1 (+ GTK 3) development files. Without them `build.sh` builds a browser-only Linux app.
- Running it on Linux: Python 3.11+, ffmpeg, a systemd user session, VRChat started once under Proton.

## Build

```sh
./build.sh
```

Puts into `dist/`: `vrvr.exe` (Windows app, embeds the stub and scripts), `vrvr` (Linux app) and `yt-dlp.exe` (the stub on its own).

## Run it on Linux

```sh
dist/vrvr               # the app: Settings & tools → Set up… → Apply
dist/vrvr setup         # or on the command line: list what it would change
dist/vrvr setup -yes    # ...and make the changes
```

After editing the proxy, worker or dashboard: `./build.sh && dist/vrvr setup -yes` (copies the new app and scripts, restarts the services that changed). Close and reopen the app window to get the new page.

**Is it working?** `vrvr setup` lists every step as `[ok]`; `python3 scripts/vrvr-check.py` (add `sabr` for a real restream test, `mf` for Proton-side decoding); the dashboard's Alerts; `journalctl --user -u vrvr-proxy | grep -E 'resolve|sabr'`.

**Off:** the Resolver switch on VRChat's own puts VRChat's `yt-dlp.exe` back; `systemctl --user disable --now vrvr-proxy vrvr-pot vrvr-stub-watch.path vrvr-update.timer` stops the rest.

## Tests

```sh
go test ./...
```

`build.sh` has to run first (the app embeds the stub). Python has no test suite yet; `scripts/vrvr-check.py` covers the setup and log signatures (`check/cases.toml`).

## Checks by kind of change

No CI: most bugs here come from YouTube, Proton, the GPU or Windows, which a hosted runner doesn't have. Run these on a Linux PC with VRChat's Proton (and NVIDIA for the decoding rows) before committing a notable change and before a release:

| Change | Check |
|---|---|
| Anything | `go test ./...`, `./build.sh`, install with `dist/vrvr setup -yes`, `python3 scripts/vrvr-check.py` |
| Proxy, SABR worker, token server | `python3 scripts/vrvr-check.py sabr` (one YouTube lookup; space them out, YouTube distrusts bursts from one address) |
| vrcnvdec, Proton fixes, decoding | `python3 scripts/vrvr-check.py mf` (local streams, no YouTube), then `mf --engine <index.m3u8 of a fresh SABR session>`: plays 40 s the way AVPro does and prints the test player's CPU. Compare runs on the same stream (switch on and off). The first run after rebuilding the plugin also rebuilds GStreamer's registry, so run twice. |
| Page, alerts | `dist/vrvr -browser -no-open -listen 127.0.0.1:9799` (below) |
| Windows code | the Windows VM (below), as a normal user |

For `mf --engine`, open a fresh session with a lookup through the proxy (`curl -G http://127.0.0.1:9698/api/getvideo --data-urlencode url=… --data-urlencode avpro=true --data-urlencode 'format=bestvideo[height<=?2160]+bestaudio/best'`) rather than reusing one VRChat is playing: a session prunes media far from its own playhead.

## Looking at the page

`dist/vrvr -browser -no-open -listen 127.0.0.1:9799` serves the page from the current build without touching the installed window. It reads the real services and state.

`pkill -f vrvr` also matches the shell running it; use a `'[v]rvr'` pattern.

## Testing the Windows app

- **Windows VM:** a Windows 10 VM is enough for the release gate (install, window, downloads, lookups). Run the app as a normal user in the desktop session, not over an admin SSH session: elevated sessions behave differently (for example, deno makes symlinks instead of junctions). In-game playback needs real hardware.
- **On Linux, the same supervisor:** `-standalone` makes the Linux app run the programs itself like on Windows, keeping everything in `~/.local/share/vrvr-standalone`. Next to the systemd setup, keep it off the real ports and VRChat folder: `-standalone -proxy-port 9799 -pot-port 4417 -listen 127.0.0.1:9731 -vrchat-dir /tmp/fakevrc` (with `/tmp/fakevrc/Tools/yt-dlp.exe`).
- **Under Wine:** the exe runs with `-browser` (WebView2 doesn't): `wine dist/vrvr.exe -browser -base 'Z:\tmp\winhome' -vrchat-dir 'Z:\tmp\fakevrc' ...`, then the stub in the fake Tools folder with `VRVR_ENDPOINT=http://127.0.0.1:9798/api/getvideo`. Wine doesn't reproduce everything (it makes relative symlinks where Windows makes junctions).

## Code rules

- Every new failure or warning log line gets an alert in `dash/alerts.go` in the same change.
- User-facing changes update the matching page in `dash/help/` and the READMEs.
- Anything that could end up in a report goes through `Scrub` in `dash/report.go`.
- No personal data in anything public: code, comments, commits, issues, release notes.

## Releases

`scripts/package-linux.sh` builds the Linux tarball (`dist/vrvr-<version>-linux-x86_64.tar.gz` + `.sha256`) with [linux/package/README.md](linux/package/README.md) as its user guide. The full release steps are in [AGENTS.md](AGENTS.md#releasing).
