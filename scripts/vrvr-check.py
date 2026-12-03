#!/usr/bin/env python3
"""VRChat video playback checks: setup, services, logs, and in-game scenario results.

    vrvr-check.py [check] [--since 3h] [--decode] [--online]
        Automatic checks. --decode runs Proton's GStreamer in the Steam runtime
        on generated test videos (~20 s). --online does one anonymous YouTube
        lookup (counts toward YouTube's limits; use sparingly).
    vrvr-check.py logs [--since 3h]     log signatures only
    vrvr-check.py sabr [URL] [--seconds 30] [--height 1440]
        SABR restream through the running vrvr-proxy (one YouTube lookup): resolves
        URL the way our stub does, then plays it in real time with Proton's GStreamer
        in the Steam runtime, seeking once halfway; reports stalls.
    vrvr-check.py mf [--gst-env "GST_X=.. GST_Y=.."]
        Media Foundation test under VRChat's Proton (no YouTube): plays local HLS test
        streams (H.264 1080p60, VP9 and AV1 1440p60, fMP4 + Opus like our restream)
        through Wine's winegstreamer with the GST_* settings from the launch options
        (or --gst-env), and reports the decoder each one used (nv* = NVDEC) and CPU time.
        Uses a throwaway prefix in ~/.cache/vrvr-check/pfx (~1 min the first time).
        --engine URL instead plays URL for 40 s through Media Engine the way AVPro does
        (D3D11, BGRA frames at 60 Hz, audio; check/mfengine.c) and reports
        stalls. Use a running SABR session's index.m3u8 to avoid a YouTube lookup.
    vrvr-check.py scenarios             in-game checklist with last results
    vrvr-check.py record ID pass|fail|partial "note"
    vrvr-check.py report                results grouped by setup

Cases live in check/cases.toml; results are appended to
~/.local/state/vrvr/test-results.jsonl ($VRC_VIDEO_RESULTS). Background: README.md.
"""

import argparse
import datetime as dt
import glob
import hashlib
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import time
import tomllib
import urllib.parse
import urllib.request

REPO = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
CASES = os.path.join(REPO, "check/cases.toml")
RESULTS = os.environ.get("VRC_VIDEO_RESULTS", os.path.expanduser("~/.local/state/vrvr/test-results.jsonl"))
HOME = os.path.expanduser("~")
STEAM = os.path.join(HOME, ".local/share/Steam")
# the logged-in account's (most recently written) localconfig.vdf
LOCALCONFIG = max(glob.glob(os.path.join(STEAM, "userdata/*/config/localconfig.vdf")), key=os.path.getmtime, default="")
CONFIGVDF = os.path.join(STEAM, "config/config.vdf")


def find_prefix():
    """VRChat's Proton prefix in whichever Steam library has it (libraries listing app 438100 first)."""
    libs, has, cur = [], set(), None
    try:
        for line in open(os.path.join(STEAM, "steamapps/libraryfolders.vdf"), encoding="utf-8", errors="replace"):
            f = line.split('"')
            if len(f) >= 4 and f[1] == "path":
                cur = f[3]
                libs.append(cur)
            elif len(f) >= 2 and f[1] == "438100" and cur:
                has.add(cur)
    except OSError:
        pass
    for lib in [l for l in libs if l in has] + [l for l in libs if l not in has] + [STEAM]:
        p = os.path.join(lib, "steamapps/compatdata/438100/pfx")
        if os.path.isdir(p):
            return p
    return os.path.join(STEAM, "steamapps/compatdata/438100/pfx")


PREFIX = find_prefix()
VRC_DIR = os.environ.get("VRCHAT_DIR") or os.path.join(PREFIX, "drive_c/users/steamuser/AppData/LocalLow/VRChat/VRChat")
PROTON_DIRS = [os.path.join(STEAM, "compatibilitytools.d"), "/usr/share/steam/compatibilitytools.d"]
SLR4 = os.path.join(STEAM, "steamapps/common/SteamLinuxRuntime_4/run")
WORK = os.path.join(HOME, ".cache/vrvr-check")
STUB_STORE = os.path.join(HOME, ".local/share/vrvr")
DEPS = os.path.join(STUB_STORE, "data/deps")

COLORS = {"PASS": "\033[32m", "WARN": "\033[33m", "FAIL": "\033[31m", "INFO": "\033[36m", "SKIP": "\033[90m"}
counts = {}


def out(status, name, detail=""):
    counts[status] = counts.get(status, 0) + 1
    c = COLORS.get(status, "") if sys.stdout.isatty() else ""
    r = "\033[0m" if c else ""
    print(f"{c}{status:4}{r} {name}" + (f": {detail}" if detail else ""))


def run(cmd, timeout=30):
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
        return p.returncode, p.stdout, p.stderr
    except (OSError, subprocess.TimeoutExpired) as exc:
        return -1, "", str(exc)


# ---------- Steam VDF helpers ----------

def vdf_block(text, key, start=0):
    """Return the {...} body following "key" at or after start, or None."""
    i = text.find('"%s"' % key, start)
    while i != -1:
        j = i + len(key) + 2
        while j < len(text) and text[j] in " \t\r\n":
            j += 1
        if j < len(text) and text[j] == "{":
            depth, k = 0, j
            while k < len(text):
                if text[k] == "{":
                    depth += 1
                elif text[k] == "}":
                    depth -= 1
                    if depth == 0:
                        return text[j + 1:k]
                elif text[k] == '"':
                    k += 1
                    while k < len(text) and text[k] != '"':
                        k += 2 if text[k] == "\\" else 1
                k += 1
            return None
        i = text.find('"%s"' % key, i + 1)
    return None


def launch_options():
    try:
        text = open(LOCALCONFIG, encoding="utf-8", errors="replace").read()
    except OSError:
        return None
    pos = 0
    while True:
        i = text.find('"438100"', pos)
        if i == -1:
            return None
        body = vdf_block(text, "438100", i)
        if body:
            m = re.search(r'^\s*"LaunchOptions"\s*"((?:[^"\\]|\\.)*)"', body, re.M)
            if m:
                return m.group(1).replace('\\"', '"').replace("\\\\", "\\")
        pos = i + 1


def proton_mapping():
    try:
        text = open(CONFIGVDF, encoding="utf-8", errors="replace").read()
    except OSError:
        return None
    ctm = vdf_block(text, "CompatToolMapping")
    body = vdf_block(ctm or "", "438100")
    m = re.search(r'"name"\s*"([^"]*)"', body or "")
    return m.group(1) if m else None


def proton_dir(name):
    for d in PROTON_DIRS:
        p = os.path.join(d, name)
        if os.path.isdir(p):
            return p
    return None


# ---------- state ----------

def stub_kind(path=None):
    """Which yt-dlp.exe is in VRChat's Tools folder: ours, other, vrchat or missing (by the copies the app keeps)."""
    path = path or os.path.join(VRC_DIR, "Tools/yt-dlp.exe")
    if not os.path.isfile(path):
        return "missing"
    data = open(path, "rb").read()
    digest = hashlib.sha256(data).digest()
    for kind, name in (("vrchat", "data/backup/vrchat-yt-dlp.exe"), ("other", "data/backup/other-stub.exe")):
        try:
            if hashlib.sha256(open(os.path.join(STUB_STORE, name), "rb").read()).digest() == digest:
                return kind
        except OSError:
            pass
    if len(data) > 15_000_000:
        return "vrchat"
    return "ours" if b"vrvr-stub" in data else "other"


def vrchat_pid():
    rc, so, _ = run(["pgrep", "-f", r"VRChat\.exe --"])
    pids = so.split()
    return int(pids[0]) if pids else None


def listening(host, port):
    fam = socket.AF_INET6 if ":" in host else socket.AF_INET
    s = socket.socket(fam, socket.SOCK_STREAM)
    s.settimeout(1)
    try:
        return s.connect_ex((host, port)) == 0
    finally:
        s.close()


def snapshot():
    proton = proton_mapping()
    pkg = ""
    if proton == "proton-cachyos-slr":
        pkg = run(["pacman", "-Q", "proton-cachyos-slr"])[1].strip()
    build = ""
    log = newest(os.path.join(VRC_DIR, "output_log_*.txt"))
    if log:
        with open(log, encoding="utf-8", errors="replace") as f:
            for _, line in zip(range(400), f):
                m = re.search(r"VRChat Build: (\S+)", line)
                if m:
                    build = m.group(1)
                    break
    setup = {"proton": proton, "proton_pkg": pkg, "launch_options": launch_options(), "stub": stub_kind()}
    fp = hashlib.sha1(json.dumps(setup, sort_keys=True).encode()).hexdigest()[:8]
    return {"setup": setup, "setup_id": fp, "vrchat_build": build}


def newest(pattern):
    files = glob.glob(pattern)
    return max(files, key=os.path.getmtime) if files else None


def last_line(path, needle):
    if not path:
        return ""
    found = ""
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            if needle in line:
                found = line.strip()
    return found[:200]


# ---------- checks ----------

def check_setup(cases):
    exp = cases["expect"]
    proton = proton_mapping()
    if proton == exp["proton"]:
        out("PASS", "Proton for VRChat", proton)
    else:
        out("FAIL", "Proton for VRChat", f"{proton!r}, expected {exp['proton']!r}")

    opts = launch_options()
    if opts is None:
        out("FAIL", "Launch options", "not found in localconfig.vdf")
    else:
        home = lambda t: t.replace("~/", os.path.expanduser("~") + "/")  # cases.toml writes paths with ~
        missing = [r for r in exp["launch_require"] if home(r["token"]) not in opts]
        bad = [r for r in exp["launch_forbid"] if r["token"] in opts]
        if not missing and not bad:
            out("PASS", "Launch options", "all required tokens present")
        for r in missing:
            out("FAIL", "Launch options missing " + r["token"], r["why"])
        for r in bad:
            out("FAIL", "Launch options contain " + r["token"], r["why"])
        print(f"     current: {opts}")

    d = os.path.expanduser(exp["plugin_dir"])
    miss = [p for p in exp["plugins"] if not os.path.isfile(os.path.join(d, p))]
    out("FAIL" if miss else "PASS", "GST_PLUGIN_PATH plugins", ("missing " + ", ".join(miss)) if miss else d)

    pd = proton_dir(proton or "")
    if not pd:
        out("FAIL", "Proton files", f"{proton} not found")
    else:
        lib = os.path.join(pd, "files/lib/x86_64-linux-gnu")
        gst = sorted(glob.glob(os.path.join(lib, "libgstreamer-1.0.so.0.*")))
        need = ["gstreamer-1.0/libgstlibav.so", "gstreamer-1.0/libgstvpx.so", "gstreamer-1.0/libgsthls.so"]
        miss = [n for n in need if not os.path.isfile(os.path.join(lib, n))]
        has_wg = bool(glob.glob(os.path.join(pd, "files/lib/wine/x86_64-unix/winegstreamer.so")))
        if miss or not has_wg:
            out("FAIL", "Proton media stack", "missing " + ", ".join(miss + ([] if has_wg else ["winegstreamer"])))
        else:
            ver = os.path.basename(gst[-1]).split(".so.0.")[-1] if gst else "?"
            out("PASS", "Proton media stack", f"winegstreamer, GStreamer lib {ver}")

    kind = stub_kind()
    if kind == "missing":
        out("FAIL", "VRChat yt-dlp stub", "missing (the app's Repair, with the Resolver switch on Ours)")
    elif kind == "vrchat":
        out("FAIL", "VRChat yt-dlp stub", "VRChat's original yt-dlp is in place: our resolver isn't used "
            "(the Resolver switch on Ours, or Repair)")
    elif kind == "ours":
        out("PASS", "VRChat yt-dlp stub", "our resolver stub (vrvr-proxy resolves; SABR restream above 1080p)")
    else:
        out("FAIL", "VRChat yt-dlp stub", "another program's stub is in place (close it, then Repair)")


def check_services():
    state = run(["systemctl", "--user", "is-active", "vrvr-proxy"])[1].strip()
    en = run(["systemctl", "--user", "is-enabled", "vrvr-proxy"])[1].strip()
    out("PASS" if state == "active" and en == "enabled" else "FAIL", "vrvr-proxy", f"{state}, {en}")
    state = run(["systemctl", "--user", "is-active", "vrvr-pot"])[1].strip()
    out("PASS" if state == "active" else "FAIL", "vrvr-pot (PO token server)", state)
    up = listening("127.0.0.1", 4416)
    out("PASS" if up else "WARN", "PO token helper :4416",
        "listening" if up else "not listening (YouTube lookups more likely to hit bot checks)")


def check_vrchat_process(cases):
    pid = vrchat_pid()
    if not pid:
        out("SKIP", "VRChat process", "not running")
        return
    try:
        env = dict(l.split("=", 1) for l in open(f"/proc/{pid}/environ").read().split("\0") if "=" in l)
        maps = open(f"/proc/{pid}/maps").read()
    except OSError as exc:
        out("WARN", "VRChat process", str(exc))
        return
    proton = proton_mapping() or ""
    out("PASS" if f"compatibilitytools.d/{proton}/" in maps else "FAIL", "VRChat running on configured Proton",
        proton if f"compatibilitytools.d/{proton}/" in maps else "running on a different Proton (restart VRChat)")
    for key in ("GST_PLUGIN_FEATURE_RANK", "GST_PLUGIN_PATH", "SOUP_FORCE_HTTP1", "PROTON_USE_PIPEWIRE"):
        tok = next((r["token"] for r in cases["expect"]["launch_require"] if r["token"].startswith(key + "=")), None)
        if tok:
            ok = env.get(key) == tok.split("=", 1)[1].replace("~/", os.path.expanduser("~") + "/")
            out("PASS" if ok else "FAIL", f"VRChat env {key}", env.get(key, "unset") +
                ("" if ok else " (launch options changed since start? restart VRChat)"))
    libs = sorted(set(re.findall(r"(libgst(?:libav|vpx|dav1d|nvcodec|vrcnvdec|rtsp)\.so|winegstreamer|winedmo)", maps)))
    if "libgstnvcodec.so" in libs and "libgstvrcnvdec.so" not in libs:
        out("FAIL", "VRChat media libraries", "bare nvcodec loaded without the vrcnvdec wrapper (breaks AVPro; rerun linux/proton/vrchat-nvdec/install.sh)")
    elif "libgstvrcnvdec.so" in libs:
        out("PASS", "VRChat media libraries", "NVDEC via vrcnvdec: " + ", ".join(libs))
        # FFmpeg decoder threads are named av:<codec>:...; with NVDEC working there should be none for video.
        cpu = set()
        for t in glob.glob(f"/proc/{pid}/task/*/comm"):
            try:
                m = re.match(r"av:(h264|vp9|av1|hevc)", open(t).read())
            except OSError:
                continue
            if m:
                cpu.add(m.group(1))
        status_log = os.path.join(HOME, ".cache/vrcnvdec.log")
        lines = open(status_log).read().splitlines() if os.path.exists(status_log) else []
        fails = [l for l in lines if "FAILED" in l]
        if cpu:
            out("WARN", "VRChat video decoding", f"CPU decoder threads for {', '.join(sorted(cpu))} although NVDEC is set up "
                "(silent fallback; seen once 2026-11-27, cause unknown). Last vrcnvdec.log lines: "
                + (" | ".join(lines[-3:]) or "none"))
        else:
            out("PASS" if lines else "INFO", "VRChat video decoding",
                ("NVDEC; last: " + lines[-1]) if lines else "no video decoder started yet (or no CPU decoder threads)")
        if fails:
            out("WARN", "vrcnvdec failures logged", f"{len(fails)}x in ~/.cache/vrcnvdec.log, last: {fails[-1]}")
    else:
        out("INFO", "VRChat media libraries", ", ".join(libs) or "none loaded yet (no video played)")

    # Download-loop check: sum of bytes received on VRChat's TCP connections over 3 s.
    def received():
        rc, so, _ = run(["ss", "-tniH", "state", "established"])
        total, lines = 0, so.splitlines()
        for a, b in zip(lines[::2], lines[1::2]):
            if f"pid={pid}," in a:
                m = re.search(r"bytes_received:(\d+)", b)
                total += int(m.group(1)) if m else 0
        return total
    r1 = received()
    time.sleep(3)
    rate = (received() - r1) / 3 / 1e6
    out("WARN" if rate > 30 else "PASS", "VRChat download rate",
        f"{rate:.1f} MB/s" + (" (runaway download? see scenario yt-long)" if rate > 30 else ""))


# ---------- logs ----------

def log_lines(kind, since):
    """Yield (datetime, line) for a log kind since the given time."""
    if kind == "proxy":
        rc, so, _ = run(["journalctl", "--user", "-u", "vrvr-proxy", "--no-pager", "-o", "short-iso",
                         "--since", since.strftime("%Y-%m-%d %H:%M:%S")], timeout=30)
        for line in so.splitlines():
            try:
                yield dt.datetime.fromisoformat(line.split()[0]).replace(tzinfo=None), line
            except (ValueError, IndexError):
                continue
        return
    if kind == "vrchat":
        files, fmt, rx = glob.glob(os.path.join(VRC_DIR, "output_log_*.txt")), "%Y.%m.%d %H:%M:%S", r"^(\d{4}\.\d\d\.\d\d \d\d:\d\d:\d\d)"
    else:
        files, fmt, rx = [os.path.join(VRC_DIR, "Tools/ytdl.log")], "%Y-%m-%d %H:%M:%S", r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)"
    cutoff = since.timestamp()
    for path in sorted(f for f in files if os.path.isfile(f) and os.path.getmtime(f) >= cutoff):
        last = None
        with open(path, encoding="utf-8", errors="replace") as f:
            for line in f:
                m = re.match(rx, line)
                if m:
                    try:
                        last = dt.datetime.strptime(m.group(1), fmt)
                    except ValueError:
                        pass
                if last and last >= since:
                    yield last, line.rstrip()


def check_logs(cases, since):
    print(f"-- log signatures since {since:%Y-%m-%d %H:%M}")
    hits = {}
    lines_by_kind = {k: list(log_lines(k, since)) for k in ("vrchat", "proxy", "stub")}
    for sig in cases.get("signature", []):
        rx = re.compile(sig["pattern"])
        found = [(t, l) for t, l in lines_by_kind[sig["log"]] if rx.search(l)]
        if found:
            hits[sig["id"]] = found
            status = {"fail": "FAIL", "warn": "WARN"}.get(sig["level"], "INFO")
            out(status, f"{sig['id']} ({sig['log']})",
                f"{len(found)}x, {found[0][0]:%H:%M:%S}-{found[-1][0]:%H:%M:%S}. {sig['meaning']}")
            if sig.get("fix"):
                print(f"     fix: {sig['fix']}")
    # Retry loop: the same URL loaded 5+ times within 2 minutes.
    loads = [(t, m.group(1)) for t, l in lines_by_kind["vrchat"]
             for m in [re.search(r"loading URL by user '[^']*': (\S+)", l)] if m]
    loops = {}
    for i, (t, url) in enumerate(loads):
        n = sum(1 for t2, u2 in loads[i:] if u2 == url and (t2 - t).total_seconds() <= 120)
        if n >= 5:
            loops[url] = max(loops.get(url, 0), n)
    for url, n in loops.items():
        out("FAIL", "player retry loop (vrchat)", f"{url} loaded {n}x within 2 min; this is what gets YouTube to rate-limit")
    if not hits and not loops:
        out("PASS", "log signatures", "none matched")
    # Context: last few resolved URLs.
    res = [(t, re.sub(r"<[^>]+>", "", l)) for t, l in lines_by_kind["vrchat"] if "resolved to" in l]
    for t, l in res[-3:]:
        m = re.search(r"URL '([^']*)' resolved to '([^']{0,90})", l)
        if m:
            print(f"     {t:%H:%M:%S} {m.group(1)} -> {m.group(2)}")


# ---------- optional tests ----------

def check_decode(cases):
    proton = proton_dir(proton_mapping() or "")
    if not proton or not os.path.exists(SLR4):
        out("SKIP", "decode test", "Proton or SteamLinuxRuntime_4 missing")
        return
    os.makedirs(WORK, exist_ok=True)
    src = os.path.join(REPO, "linux/proton/vrchat-nvdec/gsttest.c")
    exe = os.path.join(WORK, "gsttest")
    if not os.path.exists(exe) or os.path.getmtime(exe) < os.path.getmtime(src):
        flags = run(["pkg-config", "--cflags", "--libs", "gstreamer-1.0"])[1].split()
        rc, _, err = run(["gcc", "-O1", "-o", exe, src] + flags, timeout=60)
        if rc:
            out("FAIL", "decode test", "build failed: " + err[:200])
            return
    vids = {"h264-1080p60.mp4": ["-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=60", "-t", "5", "-c:v", "libx264",
                                 "-profile:v", "high", "-pix_fmt", "yuv420p"],
            "vp9-1440p60.webm": ["-f", "lavfi", "-i", "testsrc2=size=2560x1440:rate=60", "-t", "5", "-c:v", "libvpx-vp9",
                                 "-deadline", "realtime", "-cpu-used", "8"]}
    for name, args in vids.items():
        p = os.path.join(WORK, name)
        if not os.path.exists(p):
            run(["ffmpeg", "-loglevel", "error", "-y"] + args + [p], timeout=120)
    opts = launch_options() or ""
    env_tokens = [t for t in opts.split() if re.fullmatch(r"GST_PLUGIN_(FEATURE_RANK|PATH)=\S+", t)]
    lib = os.path.join(proton, "files/lib/x86_64-linux-gnu")
    script = os.path.join(WORK, "decode.sh")
    with open(script, "w") as f:
        f.write("#!/bin/sh\n"
                f"export LD_LIBRARY_PATH={lib} GST_PLUGIN_SYSTEM_PATH_1_0={lib}/gstreamer-1.0 "
                f"GST_REGISTRY_1_0={WORK}/registry.bin {' '.join(env_tokens)}\n"
                f"for v in h264-1080p60.mp4 vp9-1440p60.webm; do\n"
                f" a=$(date +%s.%N)\n"
                f" r=$(GST_DEBUG=GST_ELEMENT_FACTORY:4 {exe} \"filesrc location={WORK}/$v ! decodebin ! video/x-raw ! fakesink sync=false\" 2>&1"
                f" | grep -oE 'creating element \"(avdec_[a-z0-9]+|vp9dec|dav1ddec|nv[a-z0-9]+dec)\"|EOS ok' | sort -u | tr '\\n' ' ')\n"
                f" b=$(date +%s.%N); echo \"$v|$r|$(awk \"BEGIN{{print $b-$a}}\")\"\n"
                f"done\n")
    os.chmod(script, 0o755)
    rc, so, err = run([SLR4, "--", script], timeout=240)
    want = {"h264-1080p60.mp4": "avdec_h264", "vp9-1440p60.webm": "avdec_vp9"}
    for line in so.splitlines():
        if "|" not in line:
            continue
        v, r, secs = line.split("|")
        dec = re.findall(r'"([^"]+)"', r)
        ok = "EOS ok" in r and want[v] in dec
        speed = 5 / float(secs) if float(secs) > 0 else 0
        out("PASS" if ok and speed > 2 else "FAIL", f"decode {v} (in Steam runtime)",
            f"decoder {','.join(dec) or '?'} (expected {want[v]}), {speed:.1f}x real time" + ("" if "EOS ok" in r else ", did not finish"))
    if "|" not in so:
        out("FAIL", "decode test", (err or so)[-300:])


def check_sabr(url, seconds, height):
    """Resolve like our stub, then play through Proton's GStreamer at real speed with one seek."""
    if not os.path.exists(SLR4):
        out("SKIP", "sabr playback", "SteamLinuxRuntime_4 missing")
        return
    proton = proton_dir(proton_mapping() or "")
    lib = os.path.join(proton or "", "files/lib/x86_64-linux-gnu")
    os.makedirs(WORK, exist_ok=True)
    src = os.path.join(REPO, "check/gsthlsplay.c")
    exe = os.path.join(WORK, "gsthlsplay")
    if not os.path.exists(exe) or os.path.getmtime(exe) < os.path.getmtime(src):
        flags = run(["pkg-config", "--cflags", "--libs", "gstreamer-1.0"])[1].split()
        rc, _, err = run(["gcc", "-O1", "-o", exe, src] + flags, timeout=60)
        if rc:
            out("FAIL", "sabr playback", "build failed: " + err[:200])
            return
    fmt = "(mp4/best)[height<=?%d][height>=?64][width>=?64]" % height
    q = urllib.parse.urlencode({"url": url, "avpro": "true", "source": "vrchat", "resolver": "ours", "format": fmt})
    t0 = time.time()
    try:
        link = urllib.request.urlopen("http://127.0.0.1:9698/api/getvideo?" + q, timeout=90).read().decode().strip()
    except OSError as exc:
        out("FAIL", "sabr resolve", str(exc))
        return
    kind = "sabr" if "/sabr/" in link else "not sabr"
    out("PASS" if "/sabr/" in link else "WARN", "sabr resolve", f"{kind} in {time.time() - t0:.1f} s: {link[:90]}")
    opts = launch_options() or ""
    env_tokens = [t for t in opts.split() if re.fullmatch(r"GST_PLUGIN_FEATURE_RANK=\S+", t)]
    script = os.path.join(WORK, "hlsplay.sh")
    with open(script, "w") as f:
        f.write("#!/bin/sh\n"
                f"export LD_LIBRARY_PATH={lib} GST_PLUGIN_SYSTEM_PATH_1_0={lib}/gstreamer-1.0 "
                f"GST_REGISTRY_1_0={WORK}/registry.bin {' '.join(env_tokens)}\n"
                f'exec {exe} "$@"\n')
    os.chmod(script, 0o755)
    half = seconds / 2
    rc, so, err = run([SLR4, "--", script, link, str(seconds), str(half), "300"], timeout=seconds + 90)
    result = next((l for l in so.splitlines() if l.startswith("result")), (err or so).strip()[-200:])
    out("PASS" if result.startswith("result ok") else "FAIL", f"sabr playback {seconds:.0f} s, seek to 300 s at {half:.0f} s",
        result.removeprefix("result "))


ENGINE_CPU_FROM = 8  # s: skip Proton's start-up


def engine_cpu(seconds):
    """CPU cores the test player (mfengine.exe) used from ENGINE_CPU_FROM s to 5 s before its end,
    or None when it wasn't found. Waits while it measures."""
    pid = None
    for _ in range(240):
        r = subprocess.run(["pgrep", "-x", "mfengine.exe"], capture_output=True, text=True)
        if r.stdout.split():
            pid = r.stdout.split()[0]
            break
        time.sleep(0.5)
    if not pid:
        return None

    def ticks():
        try:
            f = open(f"/proc/{pid}/stat").read().rsplit(")", 1)[1].split()
            return int(f[11]) + int(f[12])  # utime + stime
        except (OSError, IndexError, ValueError):
            return None
    span = seconds - 5 - ENGINE_CPU_FROM
    if span <= 0:
        return None
    time.sleep(ENGINE_CPU_FROM)
    a = ticks()
    time.sleep(span)
    b = ticks()
    if a is None or b is None:
        return None
    return (b - a) / os.sysconf("SC_CLK_TCK") / span


def check_engine(url, gst_env=None, seconds=40):
    """Play url through Media Foundation's Media Engine under Proton (AVPro's path)."""
    proton = proton_dir(proton_mapping() or "")
    if not proton or not os.path.exists(SLR4):
        out("SKIP", "media engine test", "Proton or SteamLinuxRuntime_4 missing")
        return
    os.makedirs(WORK, exist_ok=True)
    src = os.path.join(REPO, "check/mfengine.c")
    exe = os.path.join(WORK, "mfengine.exe")
    if not os.path.exists(exe) or os.path.getmtime(exe) < os.path.getmtime(src):
        rc, _, err = run(["winegcc", "-b", "x86_64-windows", "-O1", "-o", exe, src, "-lmfplat", "-lmfuuid",
                          "-ld3d11", "-ldxgi", "-lole32", "-luuid", "-loleaut32"], timeout=120)
        if rc:
            out("FAIL", "media engine test", "build failed: " + err[-200:])
            return
    if gst_env is None:
        gst_env = " ".join(t for t in (launch_options() or "").split() if re.fullmatch(r"GST_PLUGIN_(FEATURE_RANK|PATH)=\S+", t))
    out("INFO", "engine GStreamer settings", gst_env or "(none)")
    pfx = os.path.join(WORK, "pfx")
    os.makedirs(pfx, exist_ok=True)
    rep = os.path.join(WORK, "engine.txt")
    if os.path.exists(rep):
        os.remove(rep)
    env = dict(os.environ, STEAM_COMPAT_CLIENT_INSTALL_PATH=STEAM, STEAM_COMPAT_DATA_PATH=pfx, SteamAppId="0", SteamGameId="0",
               GST_DEBUG="1,GST_ELEMENT_FACTORY:4", GST_DEBUG_NO_COLOR="1", MFENGINE_OUT="Z:" + rep)
    env.pop("GST_PLUGIN_PATH", None)
    env.pop("GST_PLUGIN_FEATURE_RANK", None)
    for t in gst_env.split():
        k, _, v = t.partition("=")
        env[k] = v
    # Output to a file, not a pipe: nothing reads a pipe while engine_cpu measures, and a full
    # one blocks the player (it stalled after ~5 s on its GStreamer debug output).
    errf = os.path.join(WORK, "engine-stderr.txt")
    with open(errf, "w") as ef:
        p = subprocess.Popen([SLR4, "--", os.path.join(proton, "proton"), "waitforexitandrun", exe, url, str(seconds)],
                             env=env, stdout=subprocess.DEVNULL, stderr=ef)
        cores = engine_cpu(seconds)
        try:
            p.wait(timeout=seconds + 300)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
    stderr = open(errf, errors="replace").read()
    res = open(rep).read() if os.path.exists(rep) else ""
    result = next((l for l in res.splitlines() if l.startswith("result")), "result error no report")
    size = next((l.split()[1] for l in res.splitlines() if l.startswith("video ")), "?")
    decs = sorted(set(re.findall(r'creating element "([a-z0-9_]*dec[a-z0-9_]*)"', stderr))
                  - {"decodebin", "uridecodebin", "opusdec"})
    out("PASS" if result.startswith("result ok") else "FAIL", f"media engine {seconds} s {size}",
        f"{result.removeprefix('result ')}, decoder {','.join(decs) or '?'}")
    if cores is not None:
        out("INFO", "media engine CPU", f"{cores:.2f} cores (the test player, {ENGINE_CPU_FROM}-{seconds - 5} s; "
            "compare runs on the same stream: GPU colour conversion on vs off, NVDEC vs CPU)")


def check_mf(gst_env=None):
    """Decode local HLS through Proton's Media Foundation (winegstreamer), the path AVPro uses."""
    import http.server
    import threading
    proton = proton_dir(proton_mapping() or "")
    if not proton or not os.path.exists(SLR4):
        out("SKIP", "mf test", "Proton or SteamLinuxRuntime_4 missing")
        return
    os.makedirs(WORK, exist_ok=True)
    src = os.path.join(REPO, "check/mfdecode.c")
    exe = os.path.join(WORK, "mfdecode.exe")
    if not os.path.exists(exe) or os.path.getmtime(exe) < os.path.getmtime(src):
        rc, _, err = run(["winegcc", "-b", "x86_64-windows", "-O1", "-o", exe, src,
                          "-lmfplat", "-lmfreadwrite", "-lmfuuid", "-lole32"], timeout=120)
        if rc:
            out("FAIL", "mf test", "build failed (needs wine's winegcc + clang): " + err[-200:])
            return
    hls = os.path.join(WORK, "hls")
    streams = {"h264": ("1920x1080", ["-c:v", "libx264", "-profile:v", "high", "-pix_fmt", "yuv420p"]),
               "vp9": ("2560x1440", ["-c:v", "libvpx-vp9", "-deadline", "realtime", "-cpu-used", "8"]),
               "av1": ("2560x1440", ["-c:v", "libsvtav1", "-preset", "11"])}
    for name, (size, args) in streams.items():
        d = os.path.join(hls, name)
        if not os.path.exists(os.path.join(d, "index.m3u8")):
            os.makedirs(d, exist_ok=True)
            run(["ffmpeg", "-loglevel", "error", "-y", "-f", "lavfi", "-i", f"testsrc2=size={size}:rate=60",
                 "-f", "lavfi", "-i", "sine=f=440"] + args + ["-t", "30", "-g", "120",
                 "-c:a", "libopus", "-f", "hls", "-hls_segment_type", "fmp4", "-hls_time", "4", "-hls_playlist_type", "vod",
                 os.path.join(d, "index.m3u8")], timeout=300)

    class Quiet(http.server.SimpleHTTPRequestHandler):
        def __init__(self, *a, **k):
            super().__init__(*a, directory=hls, **k)

        def log_message(self, *a):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Quiet)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    port = srv.server_address[1]
    if gst_env is None:
        gst_env = " ".join(t for t in (launch_options() or "").split() if re.fullmatch(r"GST_PLUGIN_(FEATURE_RANK|PATH)=\S+", t))
    out("INFO", "mf GStreamer settings", gst_env or "(none)")
    pfx = os.path.join(WORK, "pfx")
    os.makedirs(pfx, exist_ok=True)
    env = dict(os.environ, STEAM_COMPAT_CLIENT_INSTALL_PATH=STEAM, STEAM_COMPAT_DATA_PATH=pfx, SteamAppId="0", SteamGameId="0",
               GST_DEBUG="1,GST_ELEMENT_FACTORY:4", GST_DEBUG_NO_COLOR="1")
    env.pop("GST_PLUGIN_PATH", None)
    env.pop("GST_PLUGIN_FEATURE_RANK", None)
    for t in gst_env.split():
        k, _, v = t.partition("=")
        env[k] = v
    try:
        for name in streams:
            rep = os.path.join(WORK, f"mf-{name}.txt")
            if os.path.exists(rep):
                os.remove(rep)
            env["MFDECODE_OUT"] = "Z:" + rep
            t0 = os.times()
            p = subprocess.run([SLR4, "--", os.path.join(proton, "proton"), "waitforexitandrun", exe,
                                f"http://127.0.0.1:{port}/{name}/index.m3u8", "1800", "NV12"],
                               env=env, capture_output=True, text=True, errors="replace", timeout=400)
            t1 = os.times()
            cpu = (t1.children_user - t0.children_user) + (t1.children_system - t0.children_system)
            res = open(rep).read() if os.path.exists(rep) else ""
            result = next((l for l in res.splitlines() if l.startswith("result")), "result error no report")
            decs = sorted(set(re.findall(r'creating element "([a-z0-9_]*dec[a-z0-9_]*)"', p.stderr))
                          - {"decodebin", "uridecodebin", "opusdec"})
            out("PASS" if result.startswith("result ok") else "FAIL", f"mf {name} HLS 30 s",
                f"{result.removeprefix('result ')}, decoder {','.join(decs) or '?'}, CPU {cpu:.1f} s (incl. ~5 s Proton start)")
    finally:
        srv.shutdown()


def check_online():
    cmd = [sys.executable, "-I", os.path.join(DEPS, "yt-dlp.pyz"), "--extractor-args", "youtube:player_client=default,web_embedded",
           "-f", "(mp4/best)[height<=?1080]", "--plugin-dirs", os.path.join(DEPS, "bgutil/server/yt-dlp-plugins"),
           "--extractor-args", "youtubepot-bgutilhttp:base_url=http://localhost:4416",
           "--js-runtimes", "deno:" + os.path.join(DEPS, "deno"), "--get-url", "--ignore-config", "--no-playlist",
           "--no-warnings", "https://www.youtube.com/watch?v=aqz-KE-bpKQ"]
    t = time.time()
    rc, so, err = run(cmd, timeout=90)
    ok = rc == 0 and so.startswith("http")
    out("PASS" if ok else "FAIL", "anonymous YouTube lookup",
        f"{time.time() - t:.1f} s" + ("" if ok else ": " + (err.strip().splitlines() or ["?"])[-1][:200]))


# ---------- scenarios ----------

def load_results():
    try:
        return [json.loads(l) for l in open(RESULTS) if l.strip()]
    except OSError:
        return []


def cmd_scenarios(cases):
    res = load_results()
    sid = snapshot()["setup_id"]
    print(f"current setup id: {sid}\n")
    for sc in cases.get("scenario", []):
        mine = [r for r in res if r["scenario"] == sc["id"]]
        last = mine[-1] if mine else None
        here = [r for r in mine if r.get("setup_id") == sid]
        tag = f"last {last['result']} {last['time'][:16]}" if last else "never recorded"
        if last and here:
            tag += f"; on this setup: {sum(r['result'] == 'pass' for r in here)}/{len(here)} pass"
        print(f"[{sc['id']}] {sc['title']}  ({tag})")
        print(f"   setup:  {sc['setup']}\n   steps:  {sc['steps']}\n   expect: {sc['expect']}")
        if last and last.get("note"):
            print(f"   last note: {last['note']}")
        print()


def cmd_record(cases, sid, result, note):
    ids = [s["id"] for s in cases.get("scenario", [])]
    if sid not in ids:
        raise SystemExit(f"unknown scenario {sid!r}; known: {', '.join(ids)}")
    if result not in ("pass", "fail", "partial"):
        raise SystemExit("result must be pass, fail or partial")
    rec = {"time": dt.datetime.now().isoformat(timespec="seconds"), "scenario": sid, "result": result, "note": note}
    rec.update(snapshot())
    os.makedirs(os.path.dirname(RESULTS), exist_ok=True)
    with open(RESULTS, "a") as f:
        f.write(json.dumps(rec) + "\n")
    print(f"recorded {sid}={result} on setup {rec['setup_id']}")


def cmd_report():
    res = load_results()
    if not res:
        print("no results recorded yet")
        return
    setups = {}
    for r in res:
        setups.setdefault(r["setup_id"], {"setup": r["setup"], "rows": []})["rows"].append(r)
    for sid, s in setups.items():
        st = s["setup"]
        print(f"setup {sid}: {st.get('proton')} | stub {st.get('stub') or 'other (earlier setup)'}")
        print(f"   launch: {st.get('launch_options')}")
        by = {}
        for r in s["rows"]:
            by.setdefault(r["scenario"], []).append(r["result"])
        for sc, rs in by.items():
            print(f"   {sc:18} {rs.count('pass')} pass / {rs.count('partial')} partial / {rs.count('fail')} fail")
        print()


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("cmd", nargs="?", default="check", choices=["check", "logs", "scenarios", "record", "report", "sabr", "mf"])
    ap.add_argument("args", nargs="*")
    ap.add_argument("--since", default="3h")
    ap.add_argument("--decode", action="store_true")
    ap.add_argument("--online", action="store_true")
    ap.add_argument("--seconds", type=float, default=30, help="sabr: how long to play")
    ap.add_argument("--height", type=int, default=1440, help="sabr: VRChat's height cap to ask for")
    ap.add_argument("--gst-env", help="mf: GST_* settings to use instead of the launch options'")
    ap.add_argument("--engine", metavar="URL", help="mf: play URL through Media Engine (AVPro's path) instead")
    a = ap.parse_args()
    cases = tomllib.load(open(CASES, "rb"))
    m = re.fullmatch(r"(\d+)([mhd])", a.since)
    if not m:
        raise SystemExit("--since like 30m, 3h, 2d")
    since = dt.datetime.now() - dt.timedelta(**{{"m": "minutes", "h": "hours", "d": "days"}[m.group(2)]: int(m.group(1))})

    if a.cmd == "scenarios":
        return cmd_scenarios(cases)
    if a.cmd == "record":
        if len(a.args) < 2:
            raise SystemExit('record ID pass|fail|partial "note"')
        return cmd_record(cases, a.args[0], a.args[1], " ".join(a.args[2:]))
    if a.cmd == "report":
        return cmd_report()
    if a.cmd == "sabr":
        print("-- SABR restream")
        check_sabr(a.args[0] if a.args else "https://www.youtube.com/watch?v=aqz-KE-bpKQ", a.seconds, a.height)
        print("\n" + ", ".join(f"{k} {v}" for k, v in sorted(counts.items())))
        return 1 if counts.get("FAIL") else 0
    if a.cmd == "mf":
        print("-- Media Foundation under Proton")
        if a.engine:
            check_engine(a.engine, a.gst_env)
        else:
            check_mf(a.gst_env)
        print("\n" + ", ".join(f"{k} {v}" for k, v in sorted(counts.items())))
        return 1 if counts.get("FAIL") else 0
    if a.cmd == "check":
        print("-- setup")
        check_setup(cases)
        print("-- services")
        check_services()
        print("-- VRChat")
        check_vrchat_process(cases)
        if a.decode:
            print("-- decode (Steam runtime)")
            check_decode(cases)
        if a.online:
            print("-- online")
            check_online()
    check_logs(cases, since)
    print("\n" + ", ".join(f"{k} {v}" for k, v in sorted(counts.items())))
    return 1 if counts.get("FAIL") else 0


if __name__ == "__main__":
    sys.exit(main() or 0)
