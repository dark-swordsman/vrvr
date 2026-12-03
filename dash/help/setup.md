# Setup

<!-- only linux -->
## Install

You need VRChat on Steam under Proton (started once), Python 3.11 or newer, ffmpeg, and a systemd desktop session. The window needs WebKitGTK 4.1.

1. Close any other program that replaces VRChat's `yt-dlp.exe` (another video resolver), if one runs.
2. **Settings & tools** (top right; it opens by itself until the app is set up) → **Set up…**. It lists every change first; nothing happens until **Apply**. No root; it downloads a few hundred MB.
3. Optional: **YouTube cookies**, only if YouTube keeps asking to sign in.
4. Optional, for smoother video: Proton fixes card → **Guided fixes…**.

Everything goes into your home folder:

| Where | What |
|---|---|
| `~/.local/bin/vrvr` | the app (the services call it) |
| `~/.local/share/vrvr/app/` | the proxy, SABR worker and token-server patch |
| `~/.local/share/vrvr/data/deps/` | downloaded components (yt-dlp, deno, the PO token server) |
| `~/.local/share/vrvr/data/backup/` | VRChat's own `yt-dlp.exe` |
| `~/.config/systemd/user/vrvr-*` | the four user units |
| `~/.local/state/vrvr/` | the switches' settings, the app log, update check result |
| `~/.cache/vrvr/` | restream media while a video plays |
| VRChat's `Tools/yt-dlp.exe` | our stub (VRChat's own sits next to it as `yt-dlp-original.exe`) |

## Repair

**Repair…** (in **Settings & tools**, top right; the same button once installed) compares everything with what the app carries and fixes what differs: after installing a new version of the app, a deleted file, a service stopped by hand, VRChat moved to another Steam library. It lists the changes before making them.

## Proton fixes

Optional; without them videos play, decoded on the CPU. **Guided fixes…** walks through them in order, each with what it needs:

1. **Proton version:** `proton-cachyos-slr` for VRChat (needed for the decoder below).
2. **NVDEC decoding:** builds `vrcnvdec` so Proton decodes video on an NVIDIA GPU. It names the packages it needs. After an app update it may say **Update**: the app carries a newer plugin; updating is safe while VRChat runs, then restart VRChat.
3. **GPU colour conversion (optional):** Proton turns each video frame into the format VRChat draws on the CPU, about 1.8 CPU cores at 4K60. **Turn on** makes the NVDEC plugin do it with OpenGL on the GPU instead (about 1 core less at 4K60). Applies from VRChat's next start; **Turn off** undoes it. No launch option needed. New, so off by default.
4. **RTSP plugins:** rarely needed (RTSP streams in some worlds).
5. **Launch options:** a line to paste into VRChat's launch options in Steam (Steam rewrites its config while it runs, so the app doesn't write it).
6. **H.264 unlock:** opens `steam://unlockh264/` so Proton games can decode H.264.

## Updating

The app checks GitHub for a new release once a day and shows a notice on the Services card (and a desktop notification). It never installs anything itself: download the new version, run it, press **Repair…**. Components (yt-dlp, the token server) update by themselves daily; **Update components now** does it at once.

## Turn off or remove

- **Off for now:** Resolver → VRChat's own.
- **Remove:** **Settings & tools** (top right) → **Remove…**. It lists everything it will delete; press the button under the list twice. VRChat's own `yt-dlp.exe` goes back first. Close the window afterwards (its own data is deleted then). The Proton fixes stay; the list says how to remove them. From a terminal: `vrvr remove` lists, `vrvr remove -yes` removes.
- **Remove by hand** (without the app): Resolver → VRChat's own, then in a terminal:

```
systemctl --user disable --now vrvr-proxy vrvr-pot vrvr-stub-watch.path vrvr-update.timer
rm -r ~/.config/systemd/user/{vrvr-proxy,vrvr-pot,vrvr-update,vrvr-stub-watch}.* \
      ~/.config/systemd/user/vrvr-stub-watch.path.d ~/.local/share/vrvr \
      ~/.local/state/vrvr ~/.cache/vrvr ~/.local/bin/vrvr \
      ~/.local/share/applications/vrvr.desktop \
      ~/.local/share/icons/hicolor/scalable/apps/vrvr.svg
systemctl --user daemon-reload
```

The Proton fixes, if used: `rm -r ~/.local/share/vrchat-nvdec ~/.local/share/vrchat-gst-rtsp` and take the `GST_*` entries out of VRChat's launch options.
<!-- end -->
<!-- only windows -->
## Install

Run `vrvr.exe`; there is nothing to install. Close any other program that replaces VRChat's `yt-dlp.exe` first. SmartScreen may warn the first time (the app isn't signed): More info → Run anyway.

On first start it downloads its components (about 200 MB, ~500 MB on disk), each checked against its published SHA-256. The App card shows the progress.

| Where | What |
|---|---|
| `%LOCALAPPDATA%\vrvr\app\` | the proxy and its scripts (rewritten at each start) |
| `%LOCALAPPDATA%\vrvr\data\deps\` | downloaded components |
| `%LOCALAPPDATA%\vrvr\data\backup\` | VRChat's own `yt-dlp.exe` |
| `%LOCALAPPDATA%\vrvr\state\` | the switches' settings, update check result |
| `%LOCALAPPDATA%\vrvr\cache\` | restream media (emptied at each start) |
| `%LOCALAPPDATA%\vrvr\logs\` | `app.log`, `proxy.log`, `pot.log` |
| VRChat's `Tools\yt-dlp.exe` | our stub while the app runs |

While it runs it checks every 5 s that the stub is in place (VRChat puts its own back at each start). When you close it, VRChat's own goes back.

## Updating

The app checks GitHub for a new release once a day while open and shows a notice on the App card. It never installs anything itself: download the new `vrvr.exe` and use it in place of the old one. Components update by themselves daily; **Update components now** does it at once.

## Remove

Close the app (VRChat's own `yt-dlp.exe` goes back), then delete `%LOCALAPPDATA%\vrvr` and `vrvr.exe`. If our stub is still in VRChat's Tools folder after a crash, delete `yt-dlp.exe` there; VRChat restores its own at the next start.
<!-- end -->
