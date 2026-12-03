# What it does

VR Video Resolver makes YouTube (and other) videos in VRChat's video players play in high quality, start reliably and seek properly. It runs on your PC only; there is no server or account of ours.

## How it works

VRChat asks a program in its folder, `Tools/yt-dlp.exe`, to turn a video page link into a link the player can open. VRChat's own copy picks a 360p file for YouTube. This app puts a small **stub** in its place that asks a **proxy** running on your PC (`127.0.0.1:9698`) instead. The proxy:

- **looks the video up** with a current yt-dlp and a **PO token server** (proof that a lookup comes from a real YouTube client), anonymously unless you turn on YouTube cookies. Each link is looked up once and cached, so world players that retry in a loop don't get you rate-limited;
- **restreams** YouTube's own stream (at the player's resolution, up to 4K) as a playlist VRChat's AVPro player can play and seek, smoother in Proton than YouTube's HLS;
- **relays YouTube's HLS** (up to 1080p) with read-ahead, so slow pieces don't stall the video;
- falls back to the 360p MP4 VRChat would have used when nothing else works.

If the proxy isn't running, the stub runs VRChat's own `yt-dlp-original.exe`, so videos still play the way they did before.

## The parts

<!-- only linux -->
- **The app** (this window): shows what is happening and has the switches. Videos play whether it is open or not.
- **Background services** (systemd user units, no root): `vrvr-proxy` (the proxy), `vrvr-pot` (the PO token server), `vrvr-stub-watch.path` (puts the stub back when VRChat restores its own) and `vrvr-update.timer` (daily component and app update check).
- **Components** it downloads: yt-dlp and its SABR build, deno, the bgutil PO token server. Python and ffmpeg come from your distribution.
- **Proton fixes** (optional): NVIDIA hardware decoding inside Proton, and Steam's H.264 unlock.
<!-- end -->
<!-- only windows -->
- **The app** (this window): runs the proxy and the token server itself and keeps the stub in place. Closing it stops them and puts VRChat's own `yt-dlp.exe` back.
- **Components** it downloads: Python, ffmpeg, yt-dlp and its SABR build, deno, the bgutil PO token server.
<!-- end -->

## The switches

- **YouTube quality:** Auto (the restream at whatever the player can take; YouTube's HLS, then 360p MP4 if it fails; on Windows the restream only above 1080p and YouTube's HLS up to 1080p), HLS only (YouTube's own, up to 1080p), 360p MP4 (what VRChat does by itself).
- **Force resolution:** treats the world player's height limit as 1440p or 4K, for players that ask for less than they can show. Only with Auto, on AVPro players.
- **Resolver:** ours, or VRChat's own (turns the app's work off without uninstalling).
- **YouTube cookies:** off (anonymous) or from Firefox. The ? beside it says what is read.

Each applies from the next video that loads.

## Privacy

Nothing is sent to us: there is no telemetry and no account. Every web request the app and its parts can make is listed in [Web requests](network.md).
