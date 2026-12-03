<h1 align="center">VR Video Resolver (vrvr)</h1>

<p align="center">
  <a href="https://github.com/dark-swordsman/vrvr/releases"><img src="https://img.shields.io/github/v/release/dark-swordsman/vrvr?include_prereleases&label=version" alt="Version"></a>
  <a href="https://ko-fi.com/darkswordsman"><img src="https://img.shields.io/badge/Ko--fi-Support-FF5E5B?logo=kofi&logoColor=white" alt="Ko-fi"></a>
  <a href="https://www.patreon.com/cw/darksw"><img src="https://img.shields.io/badge/Patreon-Support-F96854?logo=patreon&logoColor=white" alt="Patreon"></a>
</p>

> [!WARNING]
> **Vibecoded:** this is AI slop. Use at your own risk.
>
> **Cookies:** the YouTube cookies setting signs lookups in with your YouTube account. YouTube may limit or ban an account it takes for a bot, so only use an account you don't mind losing.

> [!NOTE]
> **Alpha.** An early test build, shared for testing: expect things to break, and expect it to change. It has been in daily use on Linux. The Windows app has been tested in a Windows 10 VM and is used by a few testers, but in-game playback on Windows is still only lightly tested. If something goes wrong: the app's **Report a problem…** button, or an issue on this repo. VRChat's own `yt-dlp.exe` goes back when you turn it off (Linux: Resolver → VRChat's own, or Remove…; Windows: close the app).

Better YouTube (and other) video in VRChat's world video players, resolved on your own PC:

- **Higher resolution:** YouTube up to 4K instead of VRChat's usual 360p fallback, at whatever the world's player can show.
- **Smooth playback and seeking**, also under Proton on Linux, where YouTube's own streams tend to smear.
- **Fallbacks:** when the high-quality stream fails, it drops to YouTube's HLS (up to 1080p), then 360p, so videos still play.
- **A desktop app** that sets everything up, shows what's playing and how, and raises plain-language alerts when something goes wrong.

It replaces VRChat's `Tools/yt-dlp.exe` with a small stub that asks a resolver on your PC for the link. Nothing goes to a server of ours. More: [how it works](docs/dev/architecture.md).

<img width="1158" height="1204" alt="The VR Video Resolver window: charts, now playing, the quality switches and services" src="https://github.com/user-attachments/assets/713dcf73-2853-40bb-823e-784632bae093" />

## Install

Download from the [latest release](https://github.com/dark-swordsman/vrvr/releases). First, close any other program that replaces VRChat's `yt-dlp.exe` (another video resolver).

**Windows:** download `vrvr.exe` and run it; nothing to install. SmartScreen may warn (the exe is unsigned): More info → Run anyway. The first start downloads about 200 MB of components. Keep the app open while you play: closing it puts VRChat's own resolver back.

**Linux** (VRChat on Steam under Proton): you need Python 3.11+, ffmpeg, WebKitGTK 4.1 and a systemd desktop session. Unpack the tarball, run `./vrvr`, then **Settings & tools → Set up…** → Apply. Everything goes into your home folder, no root. After that it runs in the background; the app (start menu: VR Video Resolver) is only for looking at and changing things. Details: [linux/package/README.md](linux/package/README.md).

Step by step, for both: [Setup](dash/help/setup.md) (also in the app under **Help**).

## Using it

The switches apply from the next video that loads. The **?** beside each one explains every option.

- **YouTube quality:** Auto (the best the player can take, with the fallbacks above; on Windows YouTube's HLS up to 1080p and the 4K restream only above that), HLS only, or 360p MP4.
- **Force resolution:** for world players that ask for less than they can show (up to 1440p or 4K).
- **Resolver:** ours, or VRChat's own (turns everything off without uninstalling).
- **YouTube cookies:** off by default. "From Firefox" signs lookups in with your Firefox account, which helps when YouTube keeps asking to sign in, but YouTube may limit or flag that account.

On Linux, the optional **Proton fixes** (Guided fixes… in the app) add NVIDIA hardware decoding and check VRChat's launch options. With NVIDIA, an optional **GPU colour conversion** saves about one more CPU core at 4K60.

## Updating

The app checks GitHub for a new release once a day and tells you; it never installs anything by itself. Download the new version, then run it in place of the old exe (Windows), or unpack it, run it and press **Repair…** (Linux).

## Problems

- **Settings & tools → Report a problem…** builds a report with your personal data taken out, for a [GitHub issue](https://github.com/dark-swordsman/vrvr/issues).
- [Troubleshooting](dash/help/troubleshooting.md) lists the common problems and where the logs are.
- Repair (Linux) fixes whatever differs from a working install.

## Uninstall

- **Windows:** close the app (VRChat's own `yt-dlp.exe` goes back) and delete `%LOCALAPPDATA%\vrvr`.
- **Linux:** **Settings & tools → Remove…** lists everything it deletes, then removes it and puts VRChat's own `yt-dlp.exe` back. By hand: [linux/package/README.md](linux/package/README.md#turn-it-off-or-remove-it).

## Privacy

Everything runs on your PC. There is no telemetry and no server of ours. Every web request the app and its components can make, and why, is listed in [Web requests](dash/help/network.md). YouTube cookies are off unless you turn them on, and then go only to YouTube.

## Development

Building, testing and releasing: [CONTRIBUTING.md](CONTRIBUTING.md). How it works and where everything lives: [docs/dev/architecture.md](docs/dev/architecture.md).

## Credits and third-party pieces

The app downloads these on your machine; none are in this repo or in the exe: yt-dlp (Unlicense) and its SABR build, deno (MIT), bgutil-ytdlp-pot-provider (GPL-3.0; built from its release source and patched locally with `scripts/vrvr-bgutil-patch.py`, which is GPL-3.0 too since it carries snippets of it), ffmpeg (LGPL build on Windows), Python (PSF). The window uses Wails (MIT). VRCVideoCacher (EllyVR) inspired the stub-and-proxy approach and its SABR comments recorded many of the AVPro lessons; no code is taken from it.

## License

MIT, see [LICENSE](LICENSE), except `scripts/vrvr-bgutil-patch.py` (GPL-3.0).
