# Troubleshooting

Start with **Alerts** at the top of the dashboard; the logs, playback events and (Linux) Proton fixes are under **Details** at the bottom: each alert says what broke, shows the log line, and where to look. Gray with "None" means nothing known is wrong in the last 15 minutes. The bar shows the counts and the most urgent alert; a new alert opens the list over the page for a few seconds, and clicking the bar opens or closes it.

## First steps

<!-- only linux -->
1. **Settings & tools** (top right) → **Repair…**. It fixes whatever differs from a working install and lists it first.
2. Services card: `vrvr-proxy` and `vrvr-pot` running, `vrvr-stub-watch.path` active. Restart one with its button.
3. Resolver switch on **ours**.
<!-- end -->
<!-- only windows -->
1. The App card says Running and both programs run. **Restart** them from the card.
2. Resolver switch on **ours**.
3. Close the app and start it again (it puts the stub back and restarts everything).
<!-- end -->

## Common problems

**Videos play at 360p or look like VRChat's own player.** Check the Resolver switch and Now playing. "Using VRChat's own resolver" in Alerts means the switch is off. "Fell back to 360p MP4" means the better ways failed for that video; the alert's line says why.

**A video doesn't load at all.** "A video lookup failed" lists each attempt. Common causes: the video is private, region-locked or age-restricted (YouTube cookies can help with the last), or YouTube is rate-limiting (wait a few minutes). Errors in "VRChat's video player reported errors" can also be the world's player or a dead link.

**"YouTube is rejecting our PO tokens" or "PO token server can't fetch YouTube's homepage".** The token server is out of step with a YouTube change. Update components now, then restart the token server. If it stays, a newer version of the app is probably needed.

**"YouTube asked the restream to sign in (bot check)".** YouTube wants proof you're not a bot, usually because of your network's address; the 4K restream runs without cookies, so it gets stopped there and the video plays from YouTube's HLS (up to 1080p) instead. With **YouTube cookies** on, the restream tries again signed in. Otherwise wait a while; it often clears by itself.

**"YouTube cookies didn't work for a lookup".** yt-dlp couldn't use Firefox's cookies (profile not found, cookies unreadable, or signed out of YouTube). The video still plays, without them. The YouTube cookies switch's note shows which Firefox profile it reads; sign in to YouTube in that profile.

**Restream stalls or keeps restarting.** Usually YouTube throttling; it recovers by itself when data flows again. Quality → HLS avoids the restream (up to 1080p).

**"YouTube is limiting the cookie account".** YouTube flagged the signed-in account. Lookups run without cookies for an hour; consider turning cookies off.

**"Another video resolver is running".** Another program owns VRChat's `yt-dlp.exe`. Close it, then Repair (Linux) or restart the app (Windows).

<!-- only linux -->
**Video decodes on the CPU** (Decoding says CPU). Proton fixes → Guided fixes…: NVDEC needs `proton-cachyos-slr`, the built `vrcnvdec` and the launch options line, then a VRChat restart.

**"GPU colour conversion isn't working".** It's on, but Proton's OpenGL plugin is missing in the running VRChat, so video is converted on the CPU as before. Nothing breaks; turn it off in Guided fixes… and use **Report a problem…** so it can be looked at.

**"VRChat can't convert video (vrcnvdec)".** The NVDEC plugin found no GStreamer `videoconvert` in Proton, so videos may show no picture. Update or Rebuild the NVDEC plugin (Guided fixes…), restart VRChat, and report it if it stays.

**H.264 videos fail with "codec not supported".** Run the H.264 unlock (Guided fixes…, or `steam steam://unlockh264/`), then restart VRChat.

**The window is blank or white.** Start it with `WEBKIT_DISABLE_DMABUF_RENDERER=1 vrvr`, or use `vrvr -browser` (the same page in your browser).

**"already running" but no window.** Another copy holds port 9721: `ss -ltnp | grep 9721`.
<!-- end -->

## Logs

<!-- only linux -->
- Proxy and token server: `journalctl --user -u vrvr-proxy -u vrvr-pot --since -1h`
- The app: `~/.local/state/vrvr/app.log`
- Resolve lines only: `journalctl --user -u vrvr-proxy | grep -E 'resolve|sabr'`
- VRChat's own log: `output_log_*.txt` in VRChat's folder inside the Proton prefix (`steamapps/compatdata/438100/pfx/drive_c/users/steamuser/AppData/LocalLow/VRChat/VRChat/`)
- Check the install from a terminal: `vrvr setup` lists every step, `[ok]` when fine.
<!-- end -->
<!-- only windows -->
- **Settings & tools** (top right) → **Open logs folder**: `%LOCALAPPDATA%\vrvr\logs\` (`app.log`, `proxy.log`, `pot.log`).
- VRChat's own log: `output_log_*.txt` in `%USERPROFILE%\AppData\LocalLow\VRChat\VRChat\`.
<!-- end -->

The logs contain the video links you played and your user folder's path. Look through them before sharing, or use **Report a problem…** below, which takes that out.

## Report a problem

**Report a problem…** (in **Settings & tools**, top right) builds a report: the app and component versions, your system and GPU, the services, alerts, Proton fixes, recent playback events and the last hour of the logs. Before you see it, it takes out your user name and folders, the PC's name, e-mail and IP addresses, YouTube tokens and cookies, the signed links to YouTube's video servers, the share and search parts YouTube adds to links (`si=`, `pp=`), and Steam and VRChat account ids. Tick **Hide which videos I played** to replace the video ids too.

1. Say what happened, and give it a short title.
2. Read the report; edit out anything else you don't want to share. Nothing leaves your PC until you send it.
3. **Save report file** (into Downloads), then **Open GitHub issue**: a new issue opens in your browser with your text and the summary filled in. Drag the saved file into it and Submit (needs a GitHub account).

**Copy report** puts the same text on the clipboard, for sending it another way.
