# Web requests

Every request to the internet the app and the programs it runs can make: the host, when, and why. Nothing goes to us (there is no server of ours, no telemetry, no account). Built from the code (the app, the proxy, the SABR worker, the token-server patch) and from what yt-dlp and the bgutil PO token server do on their own.

Everything else stays on your PC: the stub talks to the proxy on `127.0.0.1:9698`, the proxy to the token server on `127.0.0.1:4416`, and the page to the app on `127.0.0.1` (port 9721 on Linux, 9720 on Windows). None of them listen beyond your own PC.

## While videos play

Only when a world's video player loads a video.

| Host | When | Why | By |
|---|---|---|---|
| `www.youtube.com` | each YouTube video looked up (once per link; results are cached) | the video page, YouTube's player script and its player API, to get the stream links | yt-dlp, run by the proxy and the SABR worker |
| `*.googlevideo.com` (e.g. `rr3---sn-….googlevideo.com`, `manifest.googlevideo.com`) | while a YouTube video plays | the video itself: a short check that a link works (the first 1 KB), YouTube's HLS playlist and its segments (relay), the restream's media | the proxy, the SABR worker; for plain links VRChat's player itself |
| `www.youtube.com` | when a lookup needs a token and the token server has no fresh one | the homepage and `youtubei/v1/att/get`, for the token challenge; Innertube for a visitor id | the bgutil PO token server |
| `www.google.com` | with the token challenge above | the BotGuard script the challenge names | the bgutil PO token server |
| `jnn-pa.googleapis.com` | with the token challenge above | `GenerateIT`: turns the challenge answer into a token | the bgutil PO token server |
| any other video site (Twitch, Vimeo, SoundCloud, …) | a world plays a link that isn't YouTube and isn't a plain media file | the page, to find the media link, exactly as VRChat's own `yt-dlp.exe` would | yt-dlp, run by the proxy |
| `www.youtube.com` (`/oembed`), `i.ytimg.com` | once per YouTube video shown in Now playing | its title, channel and thumbnail, fetched by the app (the page shows the thumbnail from the app, not from YouTube) | the app |

Plain media links (`.mp4`, `.m3u8`, …) and `rtsp://`/`rtmp://` links are passed to VRChat's player unchanged; the proxy doesn't fetch them. The one exception is a Dropbox share link to a media file: it is changed to Dropbox's direct link (`raw=1`), because the link as copied opens a web page instead of the video. Players without this app still need the direct link.

With **YouTube cookies** on, yt-dlp reads them from Firefox's files on your PC and sends them only to `www.youtube.com` (and YouTube's own hosts above). Nothing reads or sends cookies when the switch is off.

## Setup and updates

The first download, Repair, and the daily update check (Linux: `vrvr-update.timer`; both platforms: while the app is open, at most once a day; or **Update components now**). Each component is checked against its published SHA-256 before it replaces the old one. GitHub downloads redirect to `release-assets.githubusercontent.com` (release files) and `codeload.github.com` (source archives).

| Host | When | Why |
|---|---|---|
| `github.com` (`yt-dlp/yt-dlp-nightly-builds`) | install; daily | yt-dlp nightly and its SHA2-256SUMS |
| `github.com` (`bashonly/yt-dlp`, release `sabr`) | install; daily | yt-dlp's SABR build, used by the restream, and its sums |
| `github.com` (`denoland/deno`) | install | deno (runs YouTube's player script for yt-dlp, and the token server) and its sum |
| `api.github.com` (`Brainicism/bgutil-ytdlp-pot-provider`) | install; daily | the token server's latest release tag |
| `github.com` / `codeload.github.com` (the same repo) | install; when a new tag is out | the token server's source, built locally |
| `registry.npmjs.org` | with the token server build | its npm packages, fetched by `deno install` |
| `github.com` (`Automattic/node-canvas`) | with the token server build, when a prebuilt `canvas` exists for your system | a prebuilt `canvas` library, fetched by its install script (otherwise it is compiled locally) |
| `api.github.com` (`dark-swordsman/vrvr`) | daily; **Check for app updates** | the latest release of this app, to tell you about it. It downloads nothing |

<!-- only windows -->
## Windows only

Linux uses Python and ffmpeg from your distribution.

| Host | When | Why |
|---|---|---|
| `www.python.org` | first start | the embeddable Python the proxy runs on (pinned version and SHA-256) |
| `github.com` (`BtbN/FFmpeg-Builds`) | first start | ffmpeg (LGPL build), used by the restream, and its checksums |
| `curl.se` | first start; then every 30 days | Mozilla's root certificates (`cacert.pem` and its SHA-256), so the proxy's Python can check YouTube's certificate even when Windows hasn't loaded Google's root yet |
<!-- end -->

## Only when you click

| What | Opens |
|---|---|
| **Open release page** | the release page on `github.com` in your browser |
| **Open GitHub issue** (Report a problem) | a new issue on `github.com` in your browser, with the text you reviewed; it is sent only when you Submit there |
| Proton fixes → H.264 unlock (Linux) | `steam://unlockh264/` in Steam, which asks first |

## Not contacted

- No server of ours, no analytics, no crash reports. A bug report is only ever something you send yourself (Report a problem).
- The token server runs a fresh challenge with YouTube at most once a minute, even when yt-dlp asks for one on every retry, and the 4K restream waits longer between retries (right away, then 5, 10, 20, 30 s), so a video YouTube keeps refusing isn't retried once a second.
- deno's own update check is turned off (`DENO_NO_UPDATE_CHECK=1`); the app updates deno itself.
- yt-dlp runs with `--ignore-config` and `--no-cache-dir`, and loads its YouTube challenge solver from its own files (no remote components).

## Check it yourself

<!-- only linux -->
- Connections right now: `ss -tnp | grep -E 'python|deno|vrvr'`
- What was looked up: `journalctl --user -u vrvr-proxy | grep resolve`
<!-- end -->
<!-- only windows -->
- Connections right now: Resource Monitor → Network → TCP Connections (`python.exe`, `deno.exe`, `vrvr.exe`).
- What was looked up: `resolve` lines in `%LOCALAPPDATA%\vrvr\logs\proxy.log`.
<!-- end -->
