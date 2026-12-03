# VR Video Resolver (Linux)

Better video playback in VRChat under Proton: YouTube up to 4K through its own resolver (instead of VRChat's 360p fallback), seeking that works, and optionally NVIDIA hardware decoding.

## What you need

- VRChat on Steam under Proton, started at least once
- Python 3.11 or newer, ffmpeg, a systemd desktop session (most distributions)
- For the app's window: WebKitGTK 4.1 and GTK 3. Arch: `webkit2gtk-4.1`; Debian/Ubuntu: `libwebkit2gtk-4.1-0`; Fedora: `webkit2gtk4.1`. Without them the app doesn't start; `./vrvr setup` (below) still works.

## Install

1. Close any other program that replaces VRChat's `yt-dlp.exe` (another resolver), if one runs.
2. Unpack this folder anywhere and run `./vrvr`.
3. In the window, **Settings & tools** (top right; opens by itself on the first start) → **Set up…**. It lists everything it will install; nothing changes until you press **Apply**. It needs no root and downloads a few hundred MB (yt-dlp, deno, the PO token server).
4. Optional: **YouTube cookies** (off by default; the note under the switch says what it reads). Only if YouTube keeps asking to sign in.
5. Optional, for smoother video: Proton fixes card → **Guided fixes…** (NVIDIA hardware decoding, the launch options line for Steam).

The app's **Help** button (top right) explains what it does, setup and troubleshooting, and lists every web request it and its services can make.

After that the start menu has "VR Video Resolver", and this folder can be deleted. The background services run without the window; you only need the app to look at or change things.

Without the window: `./vrvr setup` lists the changes, `./vrvr setup -yes` makes them.

## Updating

The app checks GitHub for a new release once a day (also while it's closed, with a desktop notification) and never installs anything itself. When the Services card says a new version is available: **Open release page**, download it, unpack it, run the new `./vrvr` and press **Repair…**. "Check for app updates" checks at once.

## Is it working?

- Services card: all four services running/active; Alerts: "None".
- In VRChat, a YouTube video in a world's player plays in high resolution.
- `vrvr setup` shows every step as `[ok]`.

## If something breaks

- The app: **Repair…** (in **Settings & tools**, top right) fixes whatever differs from a working install (also after updating the app: run the new version and Repair).
- Logs: `journalctl --user -u vrvr-proxy -u vrvr-pot` and `~/.local/state/vrvr/app.log`.
- A blank window: start it with `WEBKIT_DISABLE_DMABUF_RENDERER=1 vrvr`, or use `vrvr -browser` (the same page in your browser).

## Turn it off or remove it

- Off for now: the Resolver switch on **VRChat's own** puts VRChat's `yt-dlp.exe` back.
- Something wrong: **Settings & tools** (top right) → **Report a problem…** builds a report with your personal data taken out, for a GitHub issue.
- Remove: **Settings & tools** (top right) → **Remove…** lists everything it will delete; press the button under the list twice. It puts VRChat's own `yt-dlp.exe` back first. Close the window afterwards. Without the window: `vrvr remove` lists, `vrvr remove -yes` removes.
- Remove by hand: switch the Resolver to VRChat's own, then
  ```sh
  systemctl --user disable --now vrvr-proxy vrvr-pot vrvr-stub-watch.path vrvr-update.timer
  rm -r ~/.config/systemd/user/{vrvr-proxy,vrvr-pot,vrvr-update,vrvr-stub-watch}.* \
        ~/.config/systemd/user/vrvr-stub-watch.path.d ~/.local/share/vrvr \
        ~/.local/state/vrvr ~/.cache/vrvr ~/.local/bin/vrvr \
        ~/.local/share/applications/vrvr.desktop \
        ~/.local/share/icons/hicolor/scalable/apps/vrvr.svg
  systemctl --user daemon-reload
  ```
  The Proton fixes, if you used them: `rm -r ~/.local/share/vrchat-nvdec ~/.local/share/vrchat-gst-rtsp` and take the `GST_*` entries out of VRChat's launch options.

## What it installs

All in your home folder: the app in `~/.local/bin`, its programs and downloads in `~/.local/share/vrvr`, four systemd user units in `~/.config/systemd/user`, a start menu entry, and a small stub as VRChat's `Tools/yt-dlp.exe` (VRChat's own is kept and put back when you switch). Third-party pieces it downloads: yt-dlp (Unlicense) and its SABR build, deno (MIT), bgutil-ytdlp-pot-provider (GPL-3.0). The app is MIT licensed (LICENSE).
