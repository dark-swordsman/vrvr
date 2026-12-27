#!/usr/bin/env python3
"""Local video resolver for VRChat: answers our yt-dlp.exe stub's lookups.

The stub (VRChat's Tools/yt-dlp.exe) asks GET /api/getvideo?url=...&avpro=...&format=...
and plays whatever link comes back:

- YouTube (quality auto, AVPro players): a SABR restream session at the
  player's cap (/sabr/<id>-<cap>/, fetched by vrvr-sabr-worker, served as a
  seekable HLS VOD of interleaved fMP4 fragments, which Proton's media stack
  (winegstreamer) plays smoothly);
- when that fails, or with quality hls: YouTube's HLS with the browser's
  cookies (when enabled), then without, then progressive MP4, each link
  test-fetched. YouTube HLS links go out through the HLS relay
  (/hls-relay/<id>/): the proxy serves the playlist and fetches segments ahead
  of the player, racing a second request when YouTube is slow to answer one;
- other sites through yt-dlp, or unchanged when they already point at media.

Results are cached per (URL, player) and only one lookup runs per key at a
time, so a world player retrying every few seconds causes one YouTube lookup.
Standard library only, plus ffmpeg for the restream.

    vrvr-proxy.py --listen 127.0.0.1:9698 --listen [::1]:9698

See README.md for how it is wired in.
"""

import argparse
import hashlib
import json
import os
import re
import socket
import struct
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CONTAINERS = {b"moov", b"trak", b"mdia", b"mvex", b"moof", b"traf"}
WINDOWS = os.name == "nt"
# Child processes on Windows: no console window flashing up when the proxy runs without one.
# yt-dlp runs deno for YouTube's player script; deno would otherwise check for its own updates.
os.environ.setdefault("DENO_NO_UPDATE_CHECK", "1")
NO_WINDOW = {"creationflags": 0x08000000} if WINDOWS else {}  # CREATE_NO_WINDOW


def exe(path):
    """Program path with Windows' .exe suffix where needed."""
    return path + ".exe" if WINDOWS and not path.lower().endswith(".exe") else path


def app_dir(kind):
    """Folder for "state" (settings), "cache" (restream media) or "data" (dependencies).

    Linux uses the XDG folders (~/.local/state/vrvr, ~/.cache/vrvr,
    ~/.local/share/vrvr); Windows uses %LOCALAPPDATA%\\vrvr.
    VRVR_HOME puts all three under one folder (the desktop app, tests)."""
    home = os.environ.get("VRVR_HOME")
    if home or WINDOWS:
        base = home or os.path.join(os.environ.get("LOCALAPPDATA") or os.path.expanduser("~\\AppData\\Local"),
                                    "vrvr")
        return os.path.join(base, kind)
    env, default, name = {"state": ("XDG_STATE_HOME", "~/.local/state", "vrvr"),
                          "cache": ("XDG_CACHE_HOME", "~/.cache", "vrvr"),
                          "data": ("XDG_DATA_HOME", "~/.local/share", "vrvr")}[kind]
    return os.path.join(os.environ.get(env) or os.path.expanduser(default), name)


class Unsupported(Exception):
    """Segment layout this script does not understand; pass it through."""


def iter_boxes(buf, start=0, end=None):
    """Yield (type, box_start, payload_start, box_end) for sibling boxes."""
    end = len(buf) if end is None else end
    off = start
    while off + 8 <= end:
        size, kind = struct.unpack_from(">I4s", buf, off)
        header = 8
        if size == 1:
            size = struct.unpack_from(">Q", buf, off + 8)[0]
            header = 16
        elif size == 0:
            size = end - off
        if size < header or off + size > end:
            raise Unsupported("bad box size")
        yield kind, off, off + header, off + size
        off += size


def box(kind, payload):
    return struct.pack(">I4s", len(payload) + 8, kind) + payload


def parse_init(buf):
    """Return {track_id: {"timescale", "duration", "size", "flags"}}."""
    tracks = {}
    for kind, _, p, e in iter_boxes(buf):
        if kind != b"moov":
            continue
        for k2, _, p2, e2 in iter_boxes(buf, p, e):
            if k2 == b"trak":
                track_id = timescale = None
                for k3, _, p3, e3 in iter_boxes(buf, p2, e2):
                    if k3 == b"tkhd":
                        v = buf[p3]
                        track_id = struct.unpack_from(">I", buf, p3 + (20 if v == 1 else 12))[0]
                    elif k3 == b"mdia":
                        for k4, _, p4, _ in iter_boxes(buf, p3, e3):
                            if k4 == b"mdhd":
                                v = buf[p4]
                                timescale = struct.unpack_from(">I", buf, p4 + (20 if v == 1 else 12))[0]
                if track_id and timescale:
                    tracks.setdefault(track_id, {})["timescale"] = timescale
            elif k2 == b"mvex":
                for k3, _, p3, _ in iter_boxes(buf, p2, e2):
                    if k3 == b"trex":
                        tid, _, dur, size, flags = struct.unpack_from(">5I", buf, p3 + 4)
                        tracks.setdefault(tid, {}).update(duration=dur, size=size, flags=flags)
    return tracks


def parse_traf(buf, p, e, moof_start, tracks):
    track = {"samples": []}
    tfhd = tfdt = None
    next_offset = None
    for kind, _, bp, be in iter_boxes(buf, p, e):
        if kind == b"tfhd":
            flags = struct.unpack_from(">I", buf, bp)[0] & 0xFFFFFF
            pos = bp + 4
            track["id"] = struct.unpack_from(">I", buf, pos)[0]
            pos += 4
            base = moof_start
            if flags & 0x1:
                base = struct.unpack_from(">Q", buf, pos)[0]
                pos += 8
            opt = {}
            for bit, name in ((0x2, "desc"), (0x8, "duration"), (0x10, "size"), (0x20, "flags")):
                if flags & bit:
                    opt[name] = struct.unpack_from(">I", buf, pos)[0]
                    pos += 4
            tfhd = {"flags": flags, "base": base, "opt": opt}
        elif kind == b"tfdt":
            v = buf[bp]
            tfdt = struct.unpack_from(">Q" if v == 1 else ">I", buf, bp + 4)[0]
        elif kind == b"trun":
            if tfhd is None:
                raise Unsupported("trun before tfhd")
            defaults = dict(tracks.get(track["id"], {}))
            defaults.update(tfhd["opt"])
            version = buf[bp]
            flags = struct.unpack_from(">I", buf, bp)[0] & 0xFFFFFF
            count = struct.unpack_from(">I", buf, bp + 4)[0]
            pos = bp + 8
            if flags & 0x1:
                offset = tfhd["base"] + struct.unpack_from(">i", buf, pos)[0]
                pos += 4
            elif next_offset is not None:
                offset = next_offset
            else:
                offset = tfhd["base"]
            first_flags = None
            if flags & 0x4:
                first_flags = struct.unpack_from(">I", buf, pos)[0]
                pos += 4
            track.setdefault("cto_version", version)
            if track["cto_version"] != version:
                raise Unsupported("mixed trun versions")
            for i in range(count):
                s = {}
                for bit, name in ((0x100, "duration"), (0x200, "size"), (0x400, "flags")):
                    if flags & bit:
                        s[name] = struct.unpack_from(">I", buf, pos)[0]
                        pos += 4
                    elif name in defaults:
                        s[name] = defaults[name]
                    else:
                        raise Unsupported("no default sample " + name)
                if i == 0 and first_flags is not None and not flags & 0x400:
                    s["flags"] = first_flags
                s["cto"] = buf[pos:pos + 4] if flags & 0x800 else None
                if flags & 0x800:
                    pos += 4
                s["offset"] = offset
                offset += s["size"]
                track["samples"].append(s)
            next_offset = offset
        else:
            # Encryption or sample-group boxes index samples by position, so
            # they cannot simply be carried over.
            raise Unsupported("box %r in traf" % kind)
    if tfhd is None or tfdt is None or "id" not in track:
        raise Unsupported("traf without tfhd/tfdt")
    info = tracks.get(track["id"])
    if not info or not info.get("timescale"):
        raise Unsupported("unknown track %r" % track.get("id"))
    track.update(tfdt=tfdt, timescale=info["timescale"], desc=tfhd["opt"].get("desc"))
    if any(s["cto"] is None for s in track["samples"]) and any(s["cto"] for s in track["samples"]):
        raise Unsupported("mixed composition offsets")
    return track


def build_fragment(seq, parts):
    """parts: list of (track, first_sample_index, samples, decode_time)."""
    trafs = []
    for track, _, samples, decode_time in parts:
        tfhd_flags = 0x20000 | (0x2 if track["desc"] is not None else 0)
        tfhd = struct.pack(">II", tfhd_flags, track["id"])
        if track["desc"] is not None:
            tfhd += struct.pack(">I", track["desc"])
        tfdt = struct.pack(">IQ", 1 << 24, decode_time)
        has_cto = samples[0]["cto"] is not None
        trun_flags = 0x1 | 0x100 | 0x200 | 0x400 | (0x800 if has_cto else 0)
        trun = bytearray(struct.pack(">IIi", (track["cto_version"] << 24) | trun_flags, len(samples), 0))
        for s in samples:
            trun += struct.pack(">III", s["duration"], s["size"], s["flags"])
            if has_cto:
                trun += s["cto"]
        trafs.append([box(b"tfhd", tfhd), box(b"tfdt", tfdt), trun])
    mfhd = box(b"mfhd", struct.pack(">II", 0, seq))
    moof_size = 8 + len(mfhd) + sum(8 + len(t[0]) + len(t[1]) + 8 + len(t[2]) for t in trafs)
    data_offset = moof_size + 8
    payload = bytearray(mfhd)
    for (track, _, samples, _), (tfhd, tfdt, trun) in zip(parts, trafs):
        struct.pack_into(">i", trun, 8, data_offset)
        data_offset += sum(s["size"] for s in samples)
        payload += box(b"traf", tfhd + tfdt + box(b"trun", bytes(trun)))
    return box(b"moof", bytes(payload))


def refragment(seg, tracks, chunk_seconds):
    """Return seg re-cut into interleaved fragments of about chunk_seconds."""
    out = bytearray()
    top = list(iter_boxes(seg))
    i = 0
    while i < len(top):
        kind, start, p, e = top[i]
        if kind == b"sidx":
            i += 1  # its byte ranges no longer apply
            continue
        if kind != b"moof":
            out += seg[start:e]
            i += 1
            continue
        if i + 1 >= len(top) or top[i + 1][0] != b"mdat":
            raise Unsupported("moof not followed by mdat")
        seq = 0
        trafs = []
        for k2, _, p2, e2 in iter_boxes(seg, p, e):
            if k2 == b"mfhd":
                seq = struct.unpack_from(">I", seg, p2 + 4)[0]
            elif k2 == b"traf":
                trafs.append(parse_traf(seg, p2, e2, start, tracks))
            else:
                raise Unsupported("box %r in moof" % k2)
        mdat_end = top[i + 1][3]
        for t in trafs:
            t["pos"] = 0
            t["time"] = t["tfdt"]
            for s in t["samples"]:
                if s["offset"] < top[i + 1][2] or s["offset"] + s["size"] > mdat_end:
                    raise Unsupported("sample data outside mdat")
        step = 0
        while any(t["pos"] < len(t["samples"]) for t in trafs):
            step += 1
            parts = []
            for t in trafs:
                limit = t["tfdt"] + step * chunk_seconds * t["timescale"]
                first, decode_time = t["pos"], t["time"]
                while t["pos"] < len(t["samples"]) and t["time"] < limit:
                    t["time"] += t["samples"][t["pos"]]["duration"]
                    t["pos"] += 1
                if t["pos"] > first:
                    parts.append((t, first, t["samples"][first:t["pos"]], decode_time))
            if not parts:
                continue
            out += build_fragment(seq, parts)
            data = bytearray()
            for _, _, samples, _ in parts:
                for s in samples:
                    data += seg[s["offset"]:s["offset"] + s["size"]]
            out += box(b"mdat", bytes(data))
        i += 2
    return bytes(out)


# region: SABR restream
#
# YouTube above 1080p (and whenever it serves no HLS) is only available over SABR. A session per
# (video, height cap) runs scripts/vrvr-sabr-worker.py, which streams YouTube's own fragments to disk
# and reports them. The proxy serves the video to VRChat as an HLS VOD: the playlist comes from the
# index in the init segments (exact, complete, ENDLIST), each HLS segment is one video fragment
# muxed with the audio covering it (ffmpeg, stream copy), restamped and re-cut interleaved.
# Design and measurements: in the author's notes (not published).

YT_ID = re.compile(r"(?:[?&]v=|youtu\.be/|/shorts/|/embed/|/live/|/v/)([A-Za-z0-9_-]{11})")


def youtube_id(url):
    m = YT_ID.search(url)
    return m.group(1) if m else None


def mkv_first_ts_us(path):
    """Timestamp (us) of the first block in a Matroska file, or 0."""
    b = open(path, "rb").read(1 << 16)

    def vint(i, mask=True):
        first = b[i]
        n = 1
        while n <= 8 and not first & (0x80 >> (n - 1)):
            n += 1
        v = first & ((0x80 >> (n - 1)) - 1) if mask else first
        for k in range(1, n):
            v = (v << 8) | b[i + k]
        return v, n

    def children(s, e):
        while s < e and s + 2 <= len(b):
            eid, a = vint(s, False)
            size, c = vint(s + a)
            p = s + a + c
            end = e if size == (1 << (7 * c)) - 1 else min(p + size, e)
            yield eid, p, end
            s = end

    scale = 1000000
    try:
        for eid, p, e in children(0, len(b)):
            if eid != 0x18538067:
                continue
            for cid, p2, e2 in children(p, e):
                if cid == 0x1549A966:
                    for iid, p3, e3 in children(p2, e2):
                        if iid == 0x2AD7B1:
                            scale = int.from_bytes(b[p3:e3], "big")
                elif cid == 0x1F43B675:
                    cluster_tc = 0
                    for kid, p3, e3 in children(p2, e2):
                        if kid == 0xE7:
                            cluster_tc = int.from_bytes(b[p3:e3], "big")
                        elif kid in (0xA3, 0xA0):
                            if kid == 0xA0:  # BlockGroup: its Block
                                p3 = next((q for bid, q, _ in children(p3, e3) if bid == 0xA1), None)
                                if p3 is None:
                                    continue
                            _, n = vint(p3)
                            rel = struct.unpack_from(">h", b, p3 + n)[0]
                            return (cluster_tc + rel) * scale // 1000
    except (IndexError, struct.error):
        pass
    return 0


def restamp(media, init, decode_us, seq):
    """Set each traf's tfdt to decode_us[track_id] (us) and mfhd to seq, in place."""
    tracks = parse_init(init)
    media = bytearray(media)
    for kind, _, p, e in iter_boxes(media):
        if kind != b"moof":
            continue
        for k2, _, p2, e2 in iter_boxes(media, p, e):
            if k2 == b"mfhd":
                struct.pack_into(">I", media, p2 + 4, seq)
            elif k2 == b"traf":
                tid = None
                for k3, _, p3, _ in iter_boxes(media, p2, e2):
                    if k3 == b"tfhd":
                        tid = struct.unpack_from(">I", media, p3 + 4)[0]
                    elif k3 == b"tfdt" and tid in decode_us:
                        value = decode_us[tid] * tracks[tid]["timescale"] // 1000000
                        if media[p3] == 1:
                            struct.pack_into(">Q", media, p3 + 4, value)
                        else:
                            struct.pack_into(">I", media, p3 + 4, value & 0xFFFFFFFF)
    return bytes(media)


class SabrError(Exception):
    pass


class SabrSession:
    """One video at one height cap: a worker process plus the segments built from its fragments."""

    def __init__(self, mgr, sid, url, cap, min_height=0, cookies=None):
        self.mgr = mgr
        self.min_height = min_height
        self.cookies = cookies  # --cookies-from-browser spec, or None (the default: no cookies)
        self.cookie_switched = False  # tokens_rejected already moved this session to cookies
        self.sid = sid
        self.url = url
        self.cap = cap
        self.dir = os.path.join(mgr.root, sid)
        self.raw = os.path.join(self.dir, "raw")
        os.makedirs(self.raw, exist_ok=True)
        self.cond = threading.Condition()
        self.proc = None
        self.ready = False
        self.error = None          # fatal: the session can't continue
        self.info = None           # the worker's "ready" event
        self.have = {"v": set(), "a": set()}
        self.paused = False        # worker reached its read-ahead or the end
        self.backoff_until = 0     # monotonic time until which the worker is backing off (no stall)
        self.last_frag = time.monotonic()
        self.last_access = time.monotonic()
        self.created = time.time()
        self.restarts = []         # times of failure restarts, for the budget window
        self.play_us = 0           # start of the newest segment requested
        self.worker_error = None
        self.building = {}         # segment -> Event
        self.build_lock = threading.Lock()
        self.stats = {"waits": 0, "wait_max": 0.0, "stalls": 0, "builds": 0}

    def log(self, fmt, *args):
        self.mgr.log("sabr %s: " + fmt, self.sid, *args)

    # region: worker

    def spawn(self):
        cmd = [sys.executable, "-I", self.mgr.worker, self.url, "--dir", self.raw,
               "--max-height", str(self.cap), "--ahead", str(self.mgr.ahead), "--deps", self.mgr.deps,
               "--pot-url", self.mgr.pot_url,
               # H.264 up to 1080p (lighter to decode), VP9 above; AV1 never (decoder load)
               "--vcodec", "avc1,vp9" if self.cap <= 1080 else "vp9,avc1"]
        if self.min_height and not self.ready:
            cmd += ["--min-height", str(self.min_height)]
        if self.cookies:
            cmd += ["--cookies-from-browser", self.cookies]
        self.proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                     text=True, encoding="utf-8", errors="replace", bufsize=1, **NO_WINDOW)
        proc = self.proc
        threading.Thread(target=self._read_events, args=(proc,), daemon=True).start()
        threading.Thread(target=self._read_stderr, args=(proc,), daemon=True).start()

    def _read_stderr(self, proc):
        for line in proc.stderr:
            self.log("worker: %s", line.rstrip()[:300])
            if "GVS PO Token" in line and "invalid" in line and proc is self.proc:
                self.tokens_rejected()

    def tokens_rejected(self):
        """YouTube rejects the anonymous streaming (GVS) tokens: with cookies on, start the worker
        again signed in, once per session. Signed-in streams get tokens bound to the account."""
        spec = None if self.cookies or self.cookie_switched else self.mgr.cookie_spec()
        if not spec:
            return
        with self.cond:
            if self.cookie_switched:
                return
            self.cookie_switched = True
            self.cookies = spec
            self.log("YouTube rejects the anonymous streaming tokens; trying again with cookies")
            self.restart_worker("tokens rejected", failure=False)
            self.cond.notify_all()

    def _read_events(self, proc):
        for line in proc.stdout:
            try:
                ev = json.loads(line)
            except ValueError:
                continue
            with self.cond:
                kind = ev.get("ev")
                if kind == "ready":
                    if self.ready and (ev["video"]["format_id"], len(ev["video"]["starts_us"])) != (
                            self.info["video"]["format_id"], len(self.info["video"]["starts_us"])):
                        # A restarted worker picked other formats: the fragments on disk don't fit them.
                        self.error = "formats changed after a worker restart"
                        self.log(self.error)
                    elif not self.ready:
                        self.info = ev
                        self.ready = True
                        v, a = ev["video"], ev["audio"]
                        self.log("ready: %s %s %sx%s@%s + %s %s, %d + %d fragments, %.0f s", v["format_id"],
                                 v["vcodec"], v["width"], v["height"], v["fps"], a["format_id"], a["acodec"],
                                 len(v["starts_us"]), len(a["starts_us"]), v["total_us"] / 1e6)
                elif kind == "frag":
                    self.have[ev["t"]].add(ev["seq"])
                    self.last_frag = time.monotonic()
                    self.paused = False
                elif kind == "fill":
                    self.paused = False
                    self.last_frag = time.monotonic()
                    if ev["from_us"]:
                        self.log("fill from %.1f s", ev["from_us"] / 1e6)
                elif kind in ("paused", "end"):
                    self.paused = True
                elif kind == "backoff":  # the worker waits before a retry on purpose: not a stall
                    self.backoff_until = time.monotonic() + ev.get("secs", 0) + self.mgr.stall
                    self.log("worker waits %s s before retrying", ev.get("secs"))
                elif kind == "error":
                    self.log("worker error (%s): %s", ev.get("kind"), ev.get("msg"))
                    self.worker_error = ev
                self.cond.notify_all()
        proc.wait()
        with self.cond:
            if proc is self.proc:
                self.log("worker exited (%s)", proc.returncode)
            self.cond.notify_all()

    def alive(self):
        return self.proc is not None and self.proc.poll() is None

    def send(self, **msg):
        try:
            if self.alive():
                self.proc.stdin.write(json.dumps(msg) + "\n")
                self.proc.stdin.flush()
        except (OSError, ValueError):
            pass

    def stop_worker(self):
        proc, self.proc = self.proc, None
        if proc and proc.poll() is None:
            try:
                proc.stdin.write('{"stop": true}\n')
                proc.stdin.flush()
                proc.wait(timeout=5)
            except (OSError, ValueError, subprocess.TimeoutExpired):
                proc.kill()

    def restart_worker(self, why, failure=True):
        """Replace a dead or stalled worker (a new YouTube lookup). False when out of restarts."""
        if failure:
            now = time.monotonic()
            self.restarts = [t for t in self.restarts if now - t < self.mgr.restart_window]
            if len(self.restarts) >= self.mgr.max_restarts:
                self.error = "worker %s, %d restarts in %d min already" % (
                    why, len(self.restarts), self.mgr.restart_window // 60)
                self.log(self.error)
                return False
            self.restarts.append(now)
        self.log("starting worker again (%s)%s", why,
                 ", restart %d/%d in %d min" % (len(self.restarts), self.mgr.max_restarts,
                                                self.mgr.restart_window // 60) if failure else "")
        if self.proc and self.proc.poll() is None:
            self.proc.kill()
        self.worker_error = None
        self.spawn()
        self.last_frag = time.monotonic()  # extraction takes a few seconds before any fragment
        return True

    def start(self):
        """Start the worker and wait for the index. Raises SabrError."""
        self.worker_error = None
        self.spawn()
        deadline = time.monotonic() + self.mgr.start_timeout
        with self.cond:
            while not self.ready:
                if self.worker_error or not self.alive():
                    err = self.worker_error or {"kind": "exit", "msg": "worker exited"}
                    raise SabrError("%s: %s" % (err.get("kind"), err.get("msg")))
                left = deadline - time.monotonic()
                if left <= 0:
                    raise SabrError("no index after %d s" % self.mgr.start_timeout)
                self.cond.wait(left)
        self.write_playlist()

    # endregion

    # region: timeline

    def bounds(self, i):
        starts = self.info["video"]["starts_us"]
        end = starts[i + 1] if i + 1 < len(starts) else self.info["video"]["total_us"]
        return starts[i], end

    def audio_seqs(self, start, end):
        starts = self.info["audio"]["starts_us"]
        first = max(k for k in range(len(starts)) if starts[k] <= start) if starts[0] <= start else 0
        last = first
        while last + 1 < len(starts) and starts[last + 1] < end:
            last += 1
        return list(range(first + 1, last + 2))

    def count(self):
        return len(self.info["video"]["starts_us"])

    def write_playlist(self):
        starts = self.info["video"]["starts_us"]
        durs = [self.bounds(i)[1] - self.bounds(i)[0] for i in range(len(starts))]
        lines = ["#EXTM3U", "#EXT-X-VERSION:7", "#EXT-X-TARGETDURATION:%d" % -(-max(durs) // 1000000),
                 "#EXT-X-MEDIA-SEQUENCE:0", "#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-INDEPENDENT-SEGMENTS",
                 '#EXT-X-MAP:URI="init.mp4"']
        for i, d in enumerate(durs):
            lines += ["#EXTINF:%.6f," % (d / 1e6), "seg_%d.m4s" % i]
        lines.append("#EXT-X-ENDLIST")
        self.playlist = ("\n".join(lines) + "\n").encode()

    # endregion

    # region: segments

    def missing(self, i):
        start, end = self.bounds(i)
        need = [("v", i + 1)] + [("a", s) for s in self.audio_seqs(start, end)]
        return [(t, s) for t, s in need if not os.path.exists(os.path.join(self.raw, "%s_%05d.bin" % (t, s)))]

    def wait_for(self, i):
        """Block until segment i's fragments are on disk. Raises SabrError on timeout or failure."""
        start, _ = self.bounds(i)
        t0 = time.monotonic()
        deadline = t0 + self.mgr.wait
        asked = False
        with self.cond:
            while True:
                if not self.missing(i):
                    break
                if self.error:
                    raise SabrError(self.error)
                if not self.alive() or self.worker_error:
                    if self.proc is None:  # stopped on purpose (idle)
                        ok = self.restart_worker("stopped while idle", failure=False)
                    else:
                        ok = self.restart_worker("crashed (exit %s)" % self.proc.poll() if not self.worker_error
                                                 else "failed: %s" % self.worker_error.get("kind"))
                    if not ok:
                        raise SabrError(self.error)
                    asked = False
                if not asked:
                    self.send(need=start)
                    asked = True
                    # A paused worker resumes on a need: from here on, no fragments means a stall.
                    self.paused = False
                    self.last_frag = time.monotonic()
                now = time.monotonic()
                if now >= deadline:
                    raise SabrError("segment %d not fetched after %.0f s" % (i, now - t0))
                if not self.paused and now >= self.backoff_until and now - self.last_frag > self.mgr.stall:
                    self.stats["stalls"] += 1
                    self.log("stalled: no fragment for %.0f s while segment %d waits", now - self.last_frag, i)
                    if not self.restart_worker("stalled"):
                        raise SabrError(self.error)
                    asked = False
                    continue
                self.cond.wait(min(1.0, deadline - now))
        waited = time.monotonic() - t0
        if waited > 0.05:
            self.stats["waits"] += 1
            self.stats["wait_max"] = max(self.stats["wait_max"], waited)
            self.log("segment %d: waited %.1f s for its media", i, waited)

    def segment_path(self, i):
        return os.path.join(self.dir, "seg_%d.m4s" % i)

    def build(self, i, fetch=True):
        """Return segment i's bytes, building it if needed. fetch=False: only from media on disk."""
        path = self.segment_path(i)
        while True:
            if os.path.exists(path):
                return open(path, "rb").read()
            with self.build_lock:
                ev = self.building.get(i)
                owner = ev is None
                if owner:
                    ev = self.building[i] = threading.Event()
            if not owner:
                ev.wait(self.mgr.wait + 30)
                if not fetch and not os.path.exists(path):
                    return None
                continue  # built by the other request, or it gave up (prebuild without media): try ourselves
            try:
                if self.missing(i):
                    if not fetch:
                        return None
                    self.wait_for(i)
                self._mux(i)
            finally:
                with self.build_lock:
                    self.building.pop(i, None)
                ev.set()

    def _mux(self, i):
        start, end = self.bounds(i)
        aseqs = self.audio_seqs(start, end)
        tmp = os.path.join(self.dir, ".build_%d_%d" % (i, threading.get_ident()))
        vin, ain, atrim, out = tmp + ".v", tmp + ".a", tmp + ".at.mkv", tmp + ".mp4"
        ffmpeg = self.mgr.ffmpeg
        try:
            with open(vin, "wb") as f:
                for name in ("v_init.bin", "v_%05d.bin" % (i + 1)):
                    f.write(open(os.path.join(self.raw, name), "rb").read())
            with open(ain, "wb") as f:
                for name in ["a_init.bin"] + ["a_%05d.bin" % s for s in aseqs]:
                    f.write(open(os.path.join(self.raw, name), "rb").read())
            ss, to = "%.6f" % (start / 1e6), "%.6f" % (end / 1e6)
            # Pass 1: the audio fragments straddle the segment; cut them to it (output-side, packet exact).
            run = lambda cmd: subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8",
                                             errors="replace", timeout=60, **NO_WINDOW)
            p = run([ffmpeg, "-y", "-loglevel", "error", "-copyts", "-i", ain, "-map", "0:a:0", "-c", "copy",
                     "-ss", ss, "-to", to, "-avoid_negative_ts", "disabled", "-f", "matroska", atrim])
            if p.returncode:
                raise SabrError("ffmpeg (audio trim) failed: " + p.stderr.strip()[-300:])
            audio_offset = mkv_first_ts_us(atrim)
            # Pass 2: one fragment holding the segment; AAC needs ffmpeg's edit list (+delay_moov).
            aac = self.info["audio"]["acodec"].startswith("mp4a")
            flags = "+delay_moov+default_base_moof" if aac else "+empty_moov+default_base_moof"
            p = run([ffmpeg, "-y", "-loglevel", "error", "-copyts", "-i", vin, "-i", atrim, "-map", "0:v:0",
                     "-map", "1:a:0", "-c", "copy", "-avoid_negative_ts", "disabled", "-f", "mp4",
                     "-frag_duration", "600000000", "-movflags", flags, out])
            if p.returncode:
                raise SabrError("ffmpeg (mux) failed: " + p.stderr.strip()[-300:])
            data = open(out, "rb").read()
            moof = next((s for k, s, _, _ in iter_boxes(data) if k == b"moof"), None)
            if not moof:
                raise SabrError("ffmpeg wrote no fragment")
            init, media = data[:moof], data[moof:]
            init = b"".join(init[s:e] for k, s, _, e in iter_boxes(init) if k in (b"ftyp", b"moov"))
            tracks = parse_init(init)
            vid, aid = sorted(tracks)[:2]  # ffmpeg numbers the mapped streams 1 (video), 2 (audio)
            media = restamp(media, init, {vid: start, aid: start + audio_offset}, i + 1)
            if self.mgr.chunk > 0:
                media = refragment(media, tracks, self.mgr.chunk)
            init_path = os.path.join(self.dir, "init.mp4")
            if not os.path.exists(init_path):
                with open(init_path + ".part", "wb") as f:
                    f.write(init)
                os.replace(init_path + ".part", init_path)
            with open(self.segment_path(i) + ".part", "wb") as f:
                f.write(media)
            os.replace(self.segment_path(i) + ".part", self.segment_path(i))
            self.stats["builds"] += 1
        finally:
            for f in (vin, ain, atrim, out):
                try:
                    os.unlink(f)
                except OSError:
                    pass

    def get(self, name):
        """(bytes, content type) for index.m3u8, init.mp4 or seg_N.m4s. Raises SabrError, KeyError."""
        self.last_access = time.monotonic()
        if name == "index.m3u8":
            return self.playlist, "application/vnd.apple.mpegurl"
        if self.error:
            raise SabrError(self.error)
        if name == "init.mp4":
            path = os.path.join(self.dir, "init.mp4")
            if not os.path.exists(path):
                self.build(0)
            return open(path, "rb").read(), "video/mp4"
        m = re.fullmatch(r"seg_(\d+)\.m4s", name)
        if not m or int(m.group(1)) >= self.count():
            raise KeyError(name)
        i = int(m.group(1))
        if self.proc is None and not self.error and self.missing(i):
            self.restart_worker("stopped while idle", failure=False)
        self.play_us = self.bounds(i)[0]
        self.send(play=self.play_us)
        data = self.build(i)
        for k in range(i + 1, min(i + 1 + self.mgr.prebuild, self.count())):
            if not os.path.exists(self.segment_path(k)):
                threading.Thread(target=self._prebuild, args=(k,), daemon=True).start()
        return data, "video/mp4"

    def _prebuild(self, k):
        try:
            self.build(k, fetch=False)
        except Exception as exc:  # noqa: BLE001 - a prebuild failure only costs time later
            self.log("prebuild of segment %d failed: %s", k, exc)

    # endregion

    def prune(self, keep_us):
        """Delete fragments and built segments more than keep_us from the playhead (a seek there re-fetches)."""
        if not self.ready:
            return 0
        lo, hi, freed = self.play_us - keep_us, self.play_us + keep_us, 0
        for folder, rx in ((self.raw, r"([va])_(\d{5})\.bin"), (self.dir, r"seg_(\d+)\.m4s")):
            for name in os.listdir(folder):
                m = re.fullmatch(rx, name)
                if not m:
                    continue
                if folder == self.raw:
                    starts = self.info["video" if m.group(1) == "v" else "audio"]["starts_us"]
                    k = int(m.group(2)) - 1
                    if not 0 <= k < len(starts):
                        continue
                    a = starts[k]
                    b = starts[k + 1] if k + 1 < len(starts) else a
                else:
                    k = int(m.group(1))
                    if k >= self.count():
                        continue
                    a, b = self.bounds(k)
                if b < lo or a > hi:
                    path = os.path.join(folder, name)
                    try:
                        freed += os.path.getsize(path)
                        os.unlink(path)
                    except OSError:
                        pass
        return freed

    def size(self):
        total = 0
        for base, _, files in os.walk(self.dir):
            for f in files:
                try:
                    total += os.path.getsize(os.path.join(base, f))
                except OSError:
                    pass
        return total

    def close(self, delete):
        self.stop_worker()
        if delete:
            import shutil
            shutil.rmtree(self.dir, ignore_errors=True)


class SabrManager:
    def __init__(self, root, worker, deps, ffmpeg, chunk, log, ahead=90, wait=25, stall=8, start_timeout=45,
                 prebuild=2, max_restarts=3, restart_window=600, idle_stop=120, idle_delete=600,
                 disk_cap=5 << 30, keep=300):
        self.root, self.worker, self.deps, self.ffmpeg, self.chunk, self.log = root, worker, deps, ffmpeg, chunk, log
        # the --cookies-from-browser spec a session may switch to when YouTube rejects its anonymous
        # tokens, or None (cookies off or paused); set by main() from the resolver
        self.cookie_spec = lambda: None
        self.ahead, self.wait, self.stall, self.start_timeout = ahead, wait, stall, start_timeout
        self.prebuild, self.max_restarts, self.restart_window = prebuild, max_restarts, restart_window
        self.idle_stop, self.idle_delete, self.disk_cap = idle_stop, idle_delete, disk_cap
        self.keep_us = int(max(keep, ahead + 60) * 1e6)  # never prune what the read-ahead just fetched
        self.sessions = {}
        self.pot_url = "http://127.0.0.1:4416"  # set by main()
        self.lock = threading.Lock()
        import shutil
        shutil.rmtree(root, ignore_errors=True)  # sessions don't survive a restart
        os.makedirs(root, exist_ok=True)
        threading.Thread(target=self._reaper, daemon=True).start()

    def open(self, url, cap, min_height=0, cookies=None):
        """Return the session id for (video, cap), starting a session if needed. Raises SabrError.

        min_height: only start when the video has at least this height (error kind "low").
        cookies: a --cookies-from-browser spec for a new session's worker (None: without)."""
        vid = youtube_id(url)
        if not vid:
            raise SabrError("no YouTube video id in %s" % url)
        sid = "%s-%d" % (vid, cap)
        with self.lock:
            s = self.sessions.get(sid)
            if s and s.error:
                s.close(delete=True)
                s = None
            fresh = s is None
            if fresh:
                s = self.sessions[sid] = SabrSession(self, sid, "https://www.youtube.com/watch?v=" + vid, cap,
                                                     min_height, cookies)
            s.last_access = time.monotonic()
        if fresh:
            try:
                s.start()
            except SabrError:
                with self.lock:
                    self.sessions.pop(sid, None)
                s.close(delete=True)
                raise
        else:
            with s.cond:  # a concurrent open may still be starting it
                deadline = time.monotonic() + self.start_timeout
                while not s.ready and not s.error and time.monotonic() < deadline:
                    s.cond.wait(1)
            if not s.ready:
                raise SabrError("session did not start")
        return sid

    def get(self, sid, name):
        with self.lock:
            s = self.sessions.get(sid)
        if not s:
            # Gone (proxy restart, idle cleanup) while VRChat still holds the link: the id says
            # which video and cap, so start it again rather than answer 404.
            m = re.fullmatch(r"([A-Za-z0-9_-]{11})-(\d+)", sid)
            if not m:
                raise KeyError(sid)
            self.log("sabr %s: unknown session requested (%s), starting it again", sid, name)
            self.open("https://www.youtube.com/watch?v=" + m.group(1), int(m.group(2)))
            with self.lock:
                s = self.sessions.get(sid)
        if not s or not s.ready:
            raise SabrError("session %s not ready" % sid)
        return s.get(name)

    def _reaper(self):
        while True:
            time.sleep(30)
            now = time.monotonic()
            with self.lock:
                sessions = list(self.sessions.values())
            for s in sessions:
                freed = s.prune(self.keep_us)
                if freed > 64 << 20:
                    s.log("pruned %.0f MB more than %d s from the playhead", freed / 2 ** 20, self.keep_us // 1000000)
                idle = now - s.last_access
                if idle > self.idle_delete:
                    s.log("idle %.0f s: deleted (stats %s)", idle, s.stats)
                    with self.lock:
                        self.sessions.pop(s.sid, None)
                    s.close(delete=True)
                elif idle > self.idle_stop and s.alive():
                    s.log("idle %.0f s: worker stopped", idle)
                    s.stop_worker()
            sizes = [(s.last_access, s, s.size()) for s in sessions if s.sid in self.sessions]
            total = sum(z for _, _, z in sizes)
            for _, s, z in sorted(sizes, key=lambda x: x[0]):
                if total <= self.disk_cap or now - s.last_access < 60:
                    continue
                s.log("disk cap %.1f GB reached: deleted (%.1f GB)", self.disk_cap / 2 ** 30, z / 2 ** 30)
                with self.lock:
                    self.sessions.pop(s.sid, None)
                s.close(delete=True)
                total -= z

# endregion


# region HLS relay
# YouTube's HLS segments (itag 300 etc., muxed by YouTube on request) are usually served in ~0.2 s,
# but now and then one takes 15-20 s on its first request (seen 2026-11-28: 17.6 s for a 5.5 s
# segment; 0.13 s when fetched again). Wine's HLS player reads only a little ahead, so the video
# freezes and the world's sync then seeks. The relay serves YouTube's playlist with its segments
# pointed at the proxy, fetches segments up to --hls-ahead seconds past the newest one VRChat asked
# for, and starts a second request for a segment when the first has not finished within
# --hls-hedge seconds (first answer wins).

class RelayError(Exception):
    pass


class HlsRelaySession:
    WORKERS = 3
    RETRY_AFTER = 3     # seconds before a failed segment is tried again

    def __init__(self, mgr, sid, url, text):
        self.mgr, self.sid, self.url = mgr, sid, url
        self.segs, self.durs, out, dur = [], [], [], 0.0
        for line in text.splitlines():
            s = line.strip()
            if not s:
                continue
            if s.startswith("#"):
                if s.startswith(("#EXT-X-STREAM-INF", "#EXT-X-MAP", "#EXT-X-KEY", "#EXT-X-BYTERANGE")):
                    raise RelayError("playlist uses %s" % s.split(":")[0])
                if s.startswith("#EXTINF:"):
                    try:
                        dur = float(s[8:].split(",")[0])
                    except ValueError:
                        dur = 0.0
                out.append(s)
                continue
            out.append("seg_%d.ts" % len(self.segs))
            self.segs.append(urllib.parse.urljoin(url, s))
            self.durs.append(dur)
        if not self.segs or not text.lstrip().startswith("#EXTM3U"):
            raise RelayError("not a media playlist")
        self.playlist = ("\n".join(out) + "\n").encode()
        self.data = {}          # index -> (bytes, content type)
        self.inflight = set()
        self.failed = {}        # index -> (monotonic time, error)
        self.head = 0
        self.started = False
        self.last_access = time.monotonic()
        self.closed = False
        self.cond = threading.Condition()
        self.stats = {"fetched": 0, "slow": 0, "hedged": 0, "failed": 0}
        self.reads = {}  # segment index (str) -> full reads by the player
        for _ in range(self.WORKERS):
            threading.Thread(target=self._work, daemon=True).start()

    def log(self, fmt, *args):
        self.mgr.log("hls %s: " + fmt, self.sid, *args)

    def window(self):
        """Indexes to hold: the newest requested segment and --hls-ahead seconds after it."""
        end, ahead = self.head, 0.0
        while end < len(self.segs) and ahead < self.mgr.ahead:
            ahead += self.durs[end] or 5
            end += 1
        return range(self.head, min(len(self.segs), max(end, self.head + 2)))

    def _next(self):
        now = time.monotonic()
        if not self.started or now - self.last_access > self.mgr.idle_pause:
            # Not before the first segment request (the player may start far into the video),
            return None  # and not while nobody is watching.
        for i in self.window():
            if i in self.data or i in self.inflight:
                continue
            f = self.failed.get(i)
            if f and now - f[0] < self.RETRY_AFTER:
                continue
            return i
        return None

    def _work(self):
        while True:
            with self.cond:
                i = self._next()
                while i is None and not self.closed:
                    self.cond.wait(2)
                    i = self._next()
                if self.closed:
                    return
                self.inflight.add(i)
            body, ctype, err, took, hedged = self.mgr.download(self.segs[i])
            with self.cond:
                self.inflight.discard(i)
                self.stats["fetched"] += 1
                if hedged:
                    self.stats["hedged"] += 1
                if took > 3:
                    self.stats["slow"] += 1
                if body is not None:
                    self.data[i] = (body, ctype)
                    self.failed.pop(i, None)
                else:
                    self.stats["failed"] += 1
                    self.failed[i] = (time.monotonic(), err)
                keep = range(self.head - 2, self.window().stop)
                for k in [k for k in self.data if k not in keep]:
                    del self.data[k]
                self.cond.notify_all()
            if body is None or took > 3 or hedged:
                self.log("seg %d %s after %.1f s%s", i, "ok" if body is not None else "FAILED (%s)" % err,
                         took, " (second request won)" if hedged == "won" else " (second request sent)" if hedged else "")

    def get(self, i):
        if not 0 <= i < len(self.segs):
            raise KeyError(i)
        t0 = time.monotonic()
        with self.cond:
            self.last_access = t0
            if not self.started or i != self.head:
                if self.started and not self.head <= i < self.head + 3:
                    self.log("seek: seg %d -> %d", self.head, i)
                self.head, self.started = i, True
                self.cond.notify_all()
            while i not in self.data:
                f = self.failed.get(i)
                if f and f[0] > t0 and i not in self.inflight and time.monotonic() - t0 > self.mgr.wait / 2:
                    raise RelayError("seg %d: %s" % (i, f[1]))
                left = self.mgr.wait - (time.monotonic() - t0)
                if left <= 0:
                    raise RelayError("seg %d not fetched within %.0f s" % (i, self.mgr.wait))
                self.cond.wait(left)
            return self.data[i]

    def drop_data(self):
        with self.cond:
            n = len(self.data)
            self.data.clear()
            return n

    def close(self):
        with self.cond:
            self.closed = True
            self.data.clear()
            self.cond.notify_all()


# YouTube's HLS (H.264 + AAC, muxed TS) formats: itag -> resolution and frame rate.
HLS_ITAGS = {"91": "144p30", "92": "240p30", "93": "360p30", "94": "480p30", "95": "720p30",
             "96": "1080p30", "300": "720p60", "301": "1080p60"}


class HlsRelay:
    UA = "GStreamer souphttpsrc"

    def __init__(self, base, log, ahead=90, hedge=5, wait=25, idle_pause=60, idle_delete=45 * 60):
        self.base, self.log = base, log
        self.ahead, self.hedge, self.wait = ahead, hedge, wait
        self.idle_pause, self.idle_delete = idle_pause, idle_delete
        self.sessions = {}
        self.lock = threading.Lock()
        threading.Thread(target=self._reaper, daemon=True).start()

    def open(self, url):
        """Return the relay's playlist URL for YouTube's HLS media playlist at url."""
        sid = hashlib.sha1(url.encode()).hexdigest()[:16]
        with self.lock:
            if sid in self.sessions:
                return "%s/hls-relay/%s/index.m3u8" % (self.base, sid)
        try:
            req = urllib.request.Request(url, headers={"User-Agent": self.UA})
            with urllib.request.urlopen(req, timeout=15) as r:
                text = r.read().decode("utf-8", "replace")
        except OSError as exc:
            raise RelayError("playlist fetch: %s" % exc)
        s = HlsRelaySession(self, sid, url, text)
        with self.lock:
            s = self.sessions.setdefault(sid, s)
        m = re.search(r"/itag/(\d+)/", url)
        it = m.group(1) if m else "?"
        s.log("opened: itag %s (%s), %d segments, %.0f s", it, HLS_ITAGS.get(it, "unknown"), len(s.segs), sum(s.durs))
        return "%s/hls-relay/%s/index.m3u8" % (self.base, sid)

    def session(self, sid):
        with self.lock:
            return self.sessions[sid]

    def download(self, url):
        """GET url; when no answer within self.hedge s, race a second request. Returns
        (body or None, content type, error, seconds, hedged: False / True / "won")."""
        lock, done = threading.Lock(), threading.Event()
        state = {"left": 1, "body": None, "ctype": None, "err": None, "winner": None}

        def attempt(n):
            body = ctype = err = None
            for tries in range(3):  # YouTube sometimes answers 403 at first, like on the playlist
                try:
                    req = urllib.request.Request(url, headers={"User-Agent": self.UA})
                    with urllib.request.urlopen(req, timeout=30) as r:
                        body, ctype = r.read(), r.getheader("Content-Type") or "video/mp2t"
                    break
                except urllib.error.HTTPError as exc:
                    err = "HTTP %d" % exc.code
                    if exc.code != 403:
                        break
                except OSError as exc:
                    err = str(exc)[:200]
                    break
                with lock:
                    if state["body"] is not None:
                        break
                time.sleep(1)
            with lock:
                if body is not None and state["body"] is None:
                    state["body"], state["ctype"], state["winner"] = body, ctype, n
                elif err:
                    state["err"] = err
                state["left"] -= 1
                if state["body"] is not None or state["left"] == 0:
                    done.set()

        t0 = time.monotonic()
        threading.Thread(target=attempt, args=(1,), daemon=True).start()
        hedged = False
        if not done.wait(self.hedge):
            with lock:
                if not done.is_set():
                    state["left"] += 1
                    hedged = True
                    threading.Thread(target=attempt, args=(2,), daemon=True).start()
        done.wait(70)
        with lock:
            if hedged and state["winner"] == 2:
                hedged = "won"
            return state["body"], state["ctype"], state["err"] or "timeout", time.monotonic() - t0, hedged

    def _reaper(self):
        while True:
            time.sleep(30)
            now = time.monotonic()
            with self.lock:
                sessions = list(self.sessions.values())
            for s in sessions:
                idle = now - s.last_access
                if idle > self.idle_delete:
                    s.log("idle %.0f s: closed (stats %s)", idle, s.stats)
                    with self.lock:
                        self.sessions.pop(s.sid, None)
                    s.close()
                elif idle > self.idle_pause * 2 and s.data:
                    s.drop_data()

# endregion


YOUTUBE = re.compile(r"^https?://([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)/", re.I)
# Links that already point at media: VRChat's player opens them directly.
MEDIA_EXT = re.compile(r"\.(mp4|m4v|webm|mkv|mov|m3u8|mpd|ts|flv|mp3|m4a|aac|ogg|opus|flac|wav)$", re.I)
DROPBOX = re.compile(r"^(www\.)?dropbox\.com$", re.I)


def dropbox_direct(url):
    """A Dropbox share link to a media file, changed to answer with the file (raw=1).

    As copied from Dropbox (dl=0) it answers with a web page, which the player can't open.
    Any other URL comes back unchanged."""
    parts = urllib.parse.urlsplit(url)
    if not (DROPBOX.match(parts.hostname or "") and MEDIA_EXT.search(parts.path)):
        return url
    # The other parameters (rlkey is the link's access key) stay exactly as they were.
    query = [q for q in parts.query.split("&") if q and q.split("=", 1)[0] not in ("dl", "raw")]
    return urllib.parse.urlunsplit(parts._replace(query="&".join(query + ["raw=1"])))


# Format selections for the non-SABR lookups, with VRChat's height cap. Without SABR YouTube's combined formats stop at 1080p
# (H.264 HLS); the Unity player needs a progressive http MP4 (usually 360p).
FORMAT_AVPRO = "(mp4/best)[height<=?{cap}][height>=?64][width>=?64]"
FORMAT_PROGRESSIVE = ("(mp4/best)[vcodec!^=av01][vcodec!^=vp09][vcodec!^=vp9]"
                      "[height<=?{cap}][height>=?64][width>=?64][protocol^=http]")
OK_TTL = 30 * 60        # googlevideo URLs stay valid for hours
FAIL_TTL = 120          # don't retry a failed lookup sooner than this
OTHER_OK_TTL = 60       # non-YouTube: only dedupe a looping player
COOKIE_COOLDOWN = 3600  # skip cookies this long after YouTube limits the account
# Quality setting, chosen on the dashboard or by hand, read on every lookup:
#   auto: SABR restream (fMP4) at the player's cap, at any height; if it fails, HLS (max 1080p),
#         then 360p MP4. YouTube's own HLS is MPEG-TS, which smears in Proton (lost keyframes);
#         the restream doesn't. AVPro only: the Unity player gets HLS/MP4 as with hls.
#         On Windows the restream only above 1080p (HLS plays fine there), HLS up to 1080p.
#   hls:  no restream; HLS up to VRChat's cap (max 1080p), 360p MP4 last
#   mp4:  always YouTube's combined 360p MP4 (format 18), like VRChat's own yt-dlp
# "sabr" (the old Restream setting, now what auto does) reads as auto.
QUALITY_FILE = os.path.join(app_dir("state"), "quality")
QUALITIES = ("auto", "hls", "mp4")


def quality():
    try:
        q = open(QUALITY_FILE).read().strip()
    except OSError:
        return "auto"
    return q if q in QUALITIES else "auto"


# Forced height (dashboard "Force resolution"): 0 (off), 1440 or 2160. Raises the player's own
# cap (USharpVideo asks for 720p, VideoTXL for 1080p), so the SABR restream can go above 1080p.
# Only for AVPro with quality auto; hls and mp4 ignore it.
FORCE_FILE = os.path.join(app_dir("state"), "force-height")


def force_height():
    try:
        h = int(open(FORCE_FILE).read().strip() or 0)
    except (OSError, ValueError):
        return 0
    return h if h in (1440, 2160) else 0


# YouTube cookies (dashboard "YouTube cookies", opt-in): "off" (the default) or "firefox" (the
# default Firefox profile); any other value is passed to yt-dlp's --cookies-from-browser as is.
# Read on every lookup. "auto" and "none" are the older names of firefox and off.
COOKIES_FILE = os.path.join(app_dir("state"), "cookies")


def cookie_setting():
    try:
        v = open(COOKIES_FILE).read().strip()
    except OSError:
        return "off"
    return {"auto": "firefox", "none": "off", "": "off"}.get(v, v)


def cookie_spec(setting):
    """yt-dlp --cookies-from-browser value for a setting, or None for no cookies."""
    if setting == "off":
        return None
    if setting == "firefox":
        return firefox_profile()
    return setting


ACCOUNT_LIMIT = re.compile(r"rate-limited by YouTube|confirm you.re not a bot|Sign in to confirm", re.I)


def height_cap(fmt, default=1080):
    m = re.search(r"height<=\??(\d+)", fmt or "")
    return int(m.group(1)) if m else default


class Resolver:
    """Lookups for our yt-dlp.exe stub, one at a time per key, with a result cache:
    SABR restream, cookies, then no cookies, then progressive MP4; other sites generically."""

    def __init__(self, ytdlp, deno, plugins, cookies_override, max_height):
        self.ytdlp_bin = ytdlp
        self.deno = deno
        self.plugins = plugins      # yt-dlp plugin dir with the bgutil PO token provider
        self.cookies_override = cookies_override  # --cookies: "file" = the dashboard's setting
        self.max_height = max_height
        # Survives restarts: YouTube's account limit lasts "up to an hour".
        self.state_file = os.path.join(app_dir("state"), "cookies-off-until")
        try:
            self.cookies_off_until = float(open(self.state_file).read().strip())
        except (OSError, ValueError):
            self.cookies_off_until = 0
        self.cache = {}             # key -> (expires, url or None, detail)
        self.sabr = None            # SabrManager, set by main()
        self.sabr_base = ""
        self.sabr_max_height = 2160
        self.no_hls = False
        self.relay = None           # HlsRelay, set by main()
        self.pot_url = "http://127.0.0.1:4416"  # PO token server, set by main()
        self.locks = {}
        self.lock = threading.Lock()

    @property
    def cookies(self):
        """yt-dlp --cookies-from-browser spec for this lookup, or None."""
        if self.cookies_override == "file":
            return cookie_spec(cookie_setting())
        return cookie_spec({"auto": "firefox", "none": "off"}.get(self.cookies_override, self.cookies_override))

    @staticmethod
    def probe(link):
        """Return the HTTP status of a media link, retrying YouTube's early 403s (they clear within seconds)."""
        status = None
        for attempt in range(6):
            req = urllib.request.Request(link, headers={"Range": "bytes=0-1023", "User-Agent": "GStreamer souphttpsrc"})
            try:
                with urllib.request.urlopen(req, timeout=10) as r:
                    head = r.read(1024)
                    status = r.status
                    if "/manifest/" in link and not head.lstrip().startswith(b"#EXTM3U"):
                        status = 502  # not a playlist
            except urllib.error.HTTPError as e:
                status = e.code
            except OSError:
                status = 0
            if status not in (403, 0):
                break
            time.sleep(1.5)
        return status

    def resolve(self, url, avpro, fmt, log):
        """Return (media URL or None, detail)."""
        youtube = bool(YOUTUBE.match(url))
        cap = height_cap(fmt)  # VRChat's own cap; HLS lookups clamp it to --max-height
        q = quality() if youtube else "auto"
        force = force_height() if youtube and avpro and q == "auto" else 0
        if force > cap:
            cap = force
        key = (url, avpro, cap if youtube else fmt, q)
        with self.lock:
            klock = self.locks.setdefault(key, threading.Lock())
        with klock:  # concurrent retries wait for the first lookup and share its result
            hit = self.cache.get(key)
            if hit and hit[0] > time.time():
                return hit[1], "cached: " + hit[2]
            if youtube:
                result, detail = self.resolve_youtube(url, avpro, cap, q)
                ttl = OK_TTL if result else FAIL_TTL
            else:
                result, detail = self.resolve_other(url, fmt)
                ttl = OTHER_OK_TTL
            with self.lock:
                now = time.time()
                for k in [k for k, v in self.cache.items() if v[0] <= now]:
                    del self.cache[k]
                self.cache[key] = (now + ttl, result, detail)
            log("resolve (%s, avpro=%s, cap=%s%s) %s: %s -> %s",
                "youtube" if youtube else "other", avpro, cap,
                ("" if q == "auto" else ", quality=" + q) + (", forced" if force > height_cap(fmt) else ""),
                url, detail, "ok" if result else "FAILED")
            return result, detail

    def sabr_link(self, url, cap, min_height=0):
        """Start (or reuse) a restream. It runs without cookies; when YouTube answers with its
        sign-in check ("confirm you're not a bot") and cookies are on, it tries once more with them."""
        started = time.time()
        try:
            sid = self.sabr.open(url, cap, min_height)
        except SabrError as exc:
            note = "sabr %dp: %s (%.1f s)" % (cap, str(exc)[:200], time.time() - started)
            spec = self.cookies
            if not (spec and ACCOUNT_LIMIT.search(str(exc)) and time.time() >= self.cookies_off_until):
                return None, note
            started = time.time()
            try:
                sid = self.sabr.open(url, cap, min_height, cookies=spec)
            except SabrError as exc2:
                if ACCOUNT_LIMIT.search(str(exc2)):
                    self.limit_cookies()
                return None, "%s; sabr with cookies: %s (%.1f s)" % (note, str(exc2)[:200], time.time() - started)
            return ("%s/sabr/%s/index.m3u8" % (self.sabr_base, sid),
                    "%s; sabr with cookies: ok (%.1f s)" % (note, time.time() - started))
        return "%s/sabr/%s/index.m3u8" % (self.sabr_base, sid), "sabr %dp: ok (%.1f s)" % (cap, time.time() - started)

    def limit_cookies(self):
        """YouTube limited the cookie account: no cookies for COOKIE_COOLDOWN."""
        self.cookies_off_until = time.time() + COOKIE_COOLDOWN
        try:
            os.makedirs(os.path.dirname(self.state_file), exist_ok=True)
            with open(self.state_file, "w") as f:
                f.write("%d\n" % self.cookies_off_until)
        except OSError:
            pass

    def resolve_youtube(self, url, avpro, vrc_cap, q="auto"):
        attempts, notes = [], []
        cap = min(vrc_cap, self.max_height)
        if q == "mp4":
            # Same file VRChat's own yt-dlp picks; cookies first, as for every other lookup.
            fmt = FORMAT_PROGRESSIVE.replace("[height<=?{cap}]", "[height<=?360]")
            if self.cookies and time.time() >= self.cookies_off_until:
                attempts.append(("mp4 cookies", True, fmt))
            attempts.append(("mp4 no cookies", False, fmt))
            return self.try_attempts(url, attempts, notes, cap)
        if self.sabr and avpro and q == "auto" and (vrc_cap > 1080 or not WINDOWS):
            # The restream first (above 1080p YouTube has nothing else); HLS, then 360p MP4 only
            # when it fails. On Windows only above 1080p: Windows plays YouTube's HLS fine (the
            # smearing is Proton's), and its restream can lose its tokens after a minute.
            link, note = self.sabr_link(url, min(vrc_cap, self.sabr_max_height),
                                        min_height=1081 if WINDOWS else 0)
            notes.append(note)
            if link:
                return link, "; ".join(notes)
        if self.cookies:
            if time.time() < self.cookies_off_until:
                notes.append("cookies skipped (account limited by YouTube; retrying cookies after %s)"
                             % time.strftime("%H:%M", time.localtime(self.cookies_off_until)))
            else:
                attempts.append(("cookies", True, FORMAT_AVPRO if avpro else FORMAT_PROGRESSIVE))
        attempts.append(("no cookies", False, FORMAT_AVPRO if avpro else FORMAT_PROGRESSIVE))
        if self.no_hls and avpro:  # testing: behave as if YouTube served no HLS
            attempts = []
            notes.append("HLS skipped (--no-hls)")
        if avpro:
            # Some cookie-less HLS manifests answer 404 permanently: plain MP4 then.
            attempts.append(("progressive", False, FORMAT_PROGRESSIVE))
        return self.try_attempts(url, attempts, notes, cap)

    def try_attempts(self, url, attempts, notes, cap):
        for name, cookies, fmt in attempts:
            link, detail = self.ytdlp(url, fmt.format(cap=cap), youtube=True, cookies=cookies)
            if not link:
                notes.append("%s: %s" % (name, detail))
                if cookies and ACCOUNT_LIMIT.search(detail):
                    self.limit_cookies()
                continue
            status = self.probe(link)
            kind = "hls" if "/manifest/" in link else "mp4"
            notes.append("%s: %s link %s %s" % (name, kind, "ok" if status in (200, 206) else "answered", status))
            if status in (200, 206):
                if kind == "hls" and self.relay:
                    try:
                        link = self.relay.open(link)
                        notes.append("relayed")
                    except RelayError as exc:
                        notes.append("not relayed: %s" % exc)
                return link, "; ".join(notes)
        return None, "; ".join(notes)

    def resolve_other(self, url, fmt):
        """Other sites, like VRChat's own yt-dlp: media links unchanged (Dropbox share links made direct),
        the rest through yt-dlp."""
        parts = urllib.parse.urlsplit(url)
        if parts.scheme.lower() not in ("http", "https"):
            return url, "%s link passed through" % parts.scheme
        if MEDIA_EXT.search(parts.path):
            direct = dropbox_direct(url)
            if direct != url:
                return direct, "Dropbox share link changed to the direct file"
            return url, "media link passed through"
        notes = []
        for f in ([fmt] if fmt else []) + [None]:
            link, detail = self.ytdlp(url, f, youtube=False, cookies=False)
            if link:
                return link, "yt-dlp%s: %s" % ("" if f else " (any format)", detail)
            notes.append(detail)
            if "Unsupported URL" in detail:
                break
        # Nothing yt-dlp understands: let the player try the URL itself.
        return url, "passed through after yt-dlp failed: " + "; ".join(notes)

    def ytdlp(self, url, fmt, youtube, cookies):
        """Run yt-dlp --get-url; return (link or None, detail)."""
        # A .pyz is yt-dlp's Python zipapp (the desktop app uses it: no PyInstaller binary)
        cmd = [sys.executable, "-I", self.ytdlp_bin] if self.ytdlp_bin.endswith(".pyz") else [self.ytdlp_bin]
        if fmt:
            cmd += ["-f", fmt]
        if youtube:
            cmd += ["--extractor-args", "youtube:player_client=default,web_embedded",
                    "--plugin-dirs", self.plugins,
                    "--extractor-args", "youtubepot-bgutilhttp:base_url=" + self.pot_url]
        if cookies:
            cmd += ["--cookies-from-browser", self.cookies]
        cmd += ["--js-runtimes", "deno:" + self.deno,
                "--get-url", "--encoding", "utf-8", "--ignore-config", "--no-playlist",
                "--no-cache-dir", "--no-warnings", url]
        started = time.time()
        try:
            p = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace",
                               timeout=60, **NO_WINDOW)
            lines = [l for l in p.stdout.splitlines() if re.match(r"^[a-z][a-z0-9+.-]*://", l)]
            link = lines[0] if p.returncode == 0 and lines else None
            detail = "ok" if link else (p.stderr.strip().splitlines() or ["exit %d" % p.returncode])[-1]
        except (OSError, subprocess.TimeoutExpired) as exc:
            link, detail = None, str(exc)
        return link, "%s (%.1f s)" % (detail[:200], time.time() - started)


class Proxy(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server_version = "vrvr-proxy"

    def log_message(self, fmt, *args):
        sys.stderr.write("%s %s\n" % (self.log_date_time_string(), fmt % args))

    def log_request(self, code="-", size="-"):
        pass

    def send_bytes(self, status, body, content_type, extra=()):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        for k, v in extra:
            self.send_header(k, v)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/api/getvideo" and self.command == "GET":
            return self.getvideo()
        m = re.fullmatch(r"/sabr/([A-Za-z0-9_-]+)/([A-Za-z0-9_.]+)", path)
        if m:
            return self.serve_sabr(m.group(1), m.group(2))
        if path == "/sabr/open" and self.server.sabr:
            # Testing: start (or reuse) a session; answers with the playlist URL.
            query = urllib.parse.parse_qs(self.path.split("?", 1)[1] if "?" in self.path else "")
            try:
                sid = self.server.sabr.open((query.get("url") or [""])[0],
                                            int((query.get("cap") or [self.server.sabr_max_height])[0]))
            except SabrError as exc:
                return self.send_bytes(502, ("sabr: %s\n" % exc).encode(), "text/plain")
            return self.send_bytes(200, ("%s/sabr/%s/index.m3u8\n" % (self.server.sabr_base, sid)).encode(),
                                   "text/plain")
        m = re.fullmatch(r"/hls-relay/([0-9a-f]+)/(index\.m3u8|seg_(\d+)\.ts)", path)
        if m:
            return self.serve_relay(m.group(1), m.group(3))
        self.send_bytes(404, b"not found\n", "text/plain")

    do_HEAD = do_GET

    def getvideo(self):
        query = urllib.parse.parse_qs(self.path.split("?", 1)[1] if "?" in self.path else "")
        url = (query.get("url") or [""])[0]
        avpro = (query.get("avpro") or ["true"])[0].lower() != "false"
        fmt = (query.get("format") or [""])[0]
        result, detail = self.server.resolver.resolve(url, avpro, fmt, self.log_message)
        if result:
            return self.send_bytes(200, result.encode(), "text/plain; charset=utf-8")
        self.send_bytes(500, ("resolve failed: %s\n" % detail).encode(), "text/plain; charset=utf-8")

    def serve_sabr(self, sid, name):
        if not self.server.sabr:
            return self.send_bytes(404, b"sabr off\n", "text/plain")
        t0 = time.monotonic()
        try:
            data, ctype = self.server.sabr.get(sid, name)
        except KeyError:
            # Unknown session (the proxy restarted) or file: VRChat's reload gets a new session.
            return self.send_bytes(404, b"no such session or file\n", "text/plain")
        except (SabrError, OSError, subprocess.SubprocessError) as exc:
            self.log_message("sabr %s/%s: 503 after %.1f s: %s", sid, name, time.monotonic() - t0, exc)
            return self.send_bytes(503, ("sabr: %s\n" % exc).encode(), "text/plain", [("Retry-After", "2")])
        took = time.monotonic() - t0
        if took > 1:
            self.log_message("sabr %s/%s: served after %.1f s", sid, name, took)
        self.send_bytes(200, data, ctype, [("Cache-Control", "no-cache")])

    def serve_relay(self, sid, index):
        try:
            s = self.server.relay.session(sid) if self.server.relay else None
            if s is None:
                raise KeyError(sid)
            if index is None:
                s.last_access = time.monotonic()
                return self.send_bytes(200, s.playlist, "application/vnd.apple.mpegurl",
                                       [("Cache-Control", "no-cache")])
            t0 = time.monotonic()
            body, ctype = s.get(int(index))
            # A segment read again, or read from the middle, means the player seeked inside it
            # (invisible otherwise: the relay's own seek log only sees jumps between segments).
            rng0 = re.match(r"bytes=(\d+)-", self.headers.get("Range", "").strip())
            off = int(rng0.group(1)) if rng0 else 0
            reads = s.reads.get(index, 0) + (off == 0)
            s.reads[index] = reads
            if reads > 1 or off:
                self.log_message("hls %s: seg %s read again (read %d, from byte %d)", sid, index, reads, off)
        except KeyError:
            # Unknown session (the proxy restarted): VRChat's reload resolves again.
            return self.send_bytes(404, b"no such relay session or segment\n", "text/plain")
        except RelayError as exc:
            self.log_message("hls %s: 503 for seg %s: %s", sid, index, exc)
            return self.send_bytes(503, ("relay: %s\n" % exc).encode(), "text/plain", [("Retry-After", "2")])
        took = time.monotonic() - t0
        if took > 2:
            self.log_message("hls %s: seg %s served after %.1f s wait", sid, index, took)
        size = len(body)
        rng = re.fullmatch(r"bytes=(\d*)-(\d*)", self.headers.get("Range", "").strip())
        if rng and rng.group(1):
            start = int(rng.group(1))
            end = min(int(rng.group(2)), size - 1) if rng.group(2) else size - 1
            if start <= end:
                return self.send_bytes(206, body[start:end + 1], ctype,
                                       [("Content-Range", "bytes %d-%d/%d" % (start, end, size)),
                                        ("Accept-Ranges", "bytes")])
        self.send_bytes(200, body, ctype, [("Accept-Ranges", "bytes")])

    def handle_one_request(self):
        try:
            super().handle_one_request()
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True


def hostport(value):
    host, _, port = value.rpartition(":")
    return host.strip("[]") or "127.0.0.1", int(port)


def firefox_profile():
    """yt-dlp cookie spec for Firefox's default profile (the [Install...] section of profiles.ini)."""
    bases = [os.path.join(os.environ.get("APPDATA", ""), "Mozilla", "Firefox")] if WINDOWS else [
        os.path.expanduser("~/.config/mozilla/firefox"), os.path.expanduser("~/.mozilla/firefox")]
    for base in bases:
        try:
            text = open(os.path.join(base, "profiles.ini")).read()
        except OSError:
            continue
        m = re.search(r"^\[Install[^\]]*\][^\[]*?^Default=(.+)$", text, re.M)
        if m:
            path = m.group(1).strip()
            return "firefox:" + (path if os.path.isabs(path) else os.path.normpath(os.path.join(base, path)))
    return None


def main():
    if WINDOWS:  # the desktop app reads our logs as UTF-8 (Windows defaults to the ANSI code page)
        for stream in (sys.stdout, sys.stderr):
            stream.reconfigure(encoding="utf-8", errors="replace")
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--listen", type=hostport, action="append",
                    help="address to listen on, repeatable (default 127.0.0.1:9698 and [::1]:9698)")
    ap.add_argument("--chunk", type=float, default=0.25, help="restream fragment length in seconds; 0 disables re-cutting")
    ap.add_argument("--deps", default=os.path.join(app_dir("data"), "deps"),
                    help="folder with yt-dlp, deno and bgutil/ (the desktop app downloads them)")
    ap.add_argument("--ytdlp", help="yt-dlp binary, or its zipapp as *.pyz (run with this Python); default: yt-dlp in --deps")
    ap.add_argument("--cookies", default="file", metavar="SPEC",
                    help="YouTube cookies: 'file' (default) = the dashboard's setting in <state>/cookies, read on "
                         "every lookup (off unless turned on); 'firefox' = the default Firefox profile; 'off'; or "
                         "a yt-dlp --cookies-from-browser value")
    ap.add_argument("--max-height", type=int, default=1080,
                    help="height cap for HLS lookups (YouTube's HLS stops at 1080p; above that: SABR)")
    ap.add_argument("--sabr", action=argparse.BooleanOptionalAction, default=True,
                    help="SABR restream sessions under /sabr/ (design notes not published)")
    ap.add_argument("--sabr-worker", help="vrvr-sabr-worker script (default: next to this script)")
    ap.add_argument("--sabr-dir", default=os.path.join(app_dir("cache"), "sabr"))
    ap.add_argument("--sabr-max-height", type=int, default=2160)
    ap.add_argument("--sabr-base", default="http://localhost.youtube.com:9698",
                    help="URL prefix VRChat reaches the proxy at, for session playlist links")
    ap.add_argument("--sabr-wait", type=float, default=25, help="how long a segment request waits for media")
    ap.add_argument("--sabr-disk-gb", type=float, default=5, help="disk cap for all sessions")
    ap.add_argument("--sabr-keep", type=float, default=300,
                    help="keep media within this many seconds of the playhead; the rest is deleted")
    ap.add_argument("--hls-relay", action=argparse.BooleanOptionalAction, default=True,
                    help="serve YouTube's HLS through the proxy with read-ahead (/hls-relay/)")
    ap.add_argument("--hls-ahead", type=float, default=90, help="relay: seconds of video fetched ahead")
    ap.add_argument("--hls-hedge", type=float, default=5,
                    help="relay: send a second request for a segment not fetched within this many seconds")
    ap.add_argument("--pot-url", default="http://127.0.0.1:4416", help="PO token server (bgutil)")
    ap.add_argument("--ffmpeg", help="ffmpeg binary (default: ffmpeg in --deps, else the one on PATH)")
    ap.add_argument("--no-hls", action="store_true",
                    help="testing: skip YouTube's HLS in the resolver, as if YouTube served none")
    ap.add_argument("--recut-file", nargs=3, metavar=("INIT", "SEGMENT", "OUT"),
                    help="re-cut one segment on disk and exit (for testing)")
    args = ap.parse_args()

    if args.recut_file:
        init, seg, out = args.recut_file
        data = refragment(open(seg, "rb").read(), parse_init(open(init, "rb").read()), args.chunk)
        open(out, "wb").write(data)
        return

    class V6Server(ThreadingHTTPServer):
        address_family = socket.AF_INET6

    servers = []
    for host, port in args.listen or [("127.0.0.1", 9698), ("::1", 9698)]:
        try:
            servers.append((V6Server if ":" in host else ThreadingHTTPServer)((host, port), Proxy))
        except OSError as exc:
            if args.listen:  # asked for explicitly
                raise
            sys.stderr.write("not listening on %s:%d: %s\n" % (host, port, exc))
    if not servers:
        sys.exit("vrvr-proxy: could not listen on any address")
    args.listen = [s.server_address[:2] for s in servers]
    server = servers[0]
    server.daemon_threads = True
    ytdlp = args.ytdlp or exe(os.path.join(args.deps, "yt-dlp"))
    if not args.ffmpeg:
        bundled = exe(os.path.join(args.deps, "ffmpeg"))
        args.ffmpeg = bundled if os.path.isfile(bundled) else "ffmpeg"
    server.resolver = Resolver(ytdlp, exe(os.path.join(args.deps, "deno")),
                               os.path.join(args.deps, "bgutil/server/yt-dlp-plugins"), args.cookies, args.max_height)
    server.sabr = None
    server.sabr_max_height = args.sabr_max_height
    server.sabr_base = args.sabr_base.rstrip("/")
    if args.sabr:
        here = os.path.dirname(os.path.realpath(__file__))
        worker = args.sabr_worker or next(
            (p for p in (os.path.join(here, n) for n in ("vrvr-sabr-worker", "vrvr-sabr-worker.py")) if os.path.exists(p)),
            None)
        if worker:
            def log(fmt, *a):
                sys.stderr.write("%s %s\n" % (time.strftime("%d/%b/%Y %H:%M:%S"), fmt % a))
            server.sabr = SabrManager(args.sabr_dir, worker, args.deps, args.ffmpeg, args.chunk, log,
                                      wait=args.sabr_wait, disk_cap=int(args.sabr_disk_gb * (1 << 30)),
                                      keep=args.sabr_keep)
            res = server.resolver
            server.sabr.cookie_spec = lambda: res.cookies if time.time() >= res.cookies_off_until else None
        else:
            sys.stderr.write("vrvr-sabr-worker not found next to %s: SABR off\n" % here)
    server.resolver.pot_url = args.pot_url
    if server.sabr:
        server.sabr.pot_url = args.pot_url
    server.resolver.sabr = server.sabr
    server.resolver.sabr_base = server.sabr_base
    server.resolver.sabr_max_height = args.sabr_max_height
    server.resolver.no_hls = args.no_hls
    server.relay = None
    if args.hls_relay:
        def rlog(fmt, *a):
            sys.stderr.write("%s %s\n" % (time.strftime("%d/%b/%Y %H:%M:%S"), fmt % a))
        server.relay = HlsRelay(server.sabr_base, rlog, ahead=args.hls_ahead, hedge=args.hls_hedge)
    server.resolver.relay = server.relay
    for other in servers[1:]:  # same settings and state on every listener
        other.__dict__.update({k: v for k, v in server.__dict__.items() if k not in other.__dict__ or k in (
            "daemon_threads",)})
        threading.Thread(target=other.serve_forever, daemon=True).start()
    sys.stderr.write("vrvr-proxy listening on %s, yt-dlp %s, cookies %s, sabr %s, hls relay %s\n"
                     % (", ".join("[%s]:%d" % a if ":" in a[0] else "%s:%d" % a for a in args.listen),
                        ytdlp, "from " + COOKIES_FILE if args.cookies == "file" else args.cookies, "on" if server.sabr else "off",
                        "%.0f s ahead" % args.hls_ahead if server.relay else "off"))
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
