#!/usr/bin/env python3
"""SABR fetcher for one YouTube video: one process per restream session, run by vrvr-proxy.

Uses the yt-dlp SABR build as a library (zipapp, protobug bundled): extracts once, picks a
video and an audio format, then streams YouTube's own fragments into --dir:

    v_init.bin a_init.bin          init segments (WebM with Cues, or fMP4 with sidx)
    v_00001.bin a_00001.bin ...    fragments by SABR sequence number (1-based), written atomically

Fragments on disk are kept, so seeks back and worker restarts don't fetch them again.

Talks to the proxy in JSON lines.
  stdout: {"ev": "ready", "video": {...}, "audio": {...}}   formats and both indexes (starts in us)
          {"ev": "frag", "t": "v"|"a", "seq": N}            a fragment is on disk
          {"ev": "fill", "from_us": T}                      a new SABR stream started at T
          {"ev": "paused"} / {"ev": "end"}                  read-ahead reached / stream reached the end
          {"ev": "error", "kind": "limit"|"extract"|"low"|"stream", "msg": "..."}   fatal, the worker exits
  stdin:  {"play": T}   newest position the player asked for (us); read-ahead is measured from it
          {"need": T}   the player waits for media at T (us); seeks the stream if T isn't coming soon
          {"stop": true}
  EOF on stdin stops the worker.

Research counterpart: scripts/vrvr-sabr-probe.py.
"""

import argparse
import json
import os
import struct
import sys
import threading
import time

WINDOWS = os.name == "nt"
# Same default as vrvr-proxy's --deps (the proxy always passes it).
DEPS = os.path.join(os.environ["VRVR_HOME"], "data") if os.environ.get("VRVR_HOME") else (
    os.path.join(os.environ.get("LOCALAPPDATA", ""), "vrvr", "data") if WINDOWS
    else os.path.join(os.environ.get("XDG_DATA_HOME") or os.path.expanduser("~/.local/share"), "vrvr"))
DEPS = os.path.join(DEPS, "deps")
ACCOUNT_LIMIT = ("rate-limited by YouTube", "confirm you", "Sign in to confirm")

out_lock = threading.Lock()


def retry_sleep(n=0, **_):
    """Pause before SABR stream retry n+1 (n=0 is the first retry): the first right away, then
    5, 10, 20 s, then 30 s each, so a stream YouTube keeps refusing (rejected tokens) isn't
    hammered once a second. Tells the proxy, so it doesn't count the wait as a stall."""
    delay = 0 if n <= 0 else min(5 * 2 ** (n - 1), 30)
    if delay:
        emit("backoff", secs=delay)
    return delay


def emit(ev, **kw):
    with out_lock:
        sys.stdout.write(json.dumps(dict(ev=ev, **kw)) + "\n")
        sys.stdout.flush()


def say(msg):
    sys.stderr.write(msg + "\n")
    sys.stderr.flush()


# region: indexes

def _vint(b, i, mask=True):
    first = b[i]
    n = 1
    while n <= 8 and not first & (0x80 >> (n - 1)):
        n += 1
    v = first & ((0x80 >> (n - 1)) - 1) if mask else first
    for k in range(1, n):
        v = (v << 8) | b[i + k]
    return v, n


def _ebml_children(b, s, e):
    while s < e:
        eid, a = _vint(b, s, False)
        size, c = _vint(b, s + a)
        p = s + a + c
        unknown = size == (1 << (7 * c)) - 1
        end = e if unknown else min(p + size, e)
        yield eid, p, end
        s = end


def webm_index(b):
    """Cluster start times (us) and total duration (us) from a WebM init segment's Cues."""
    scale, duration, cues = 1000000, None, []
    for eid, p, e in _ebml_children(b, 0, len(b)):
        if eid != 0x18538067:  # Segment
            continue
        for cid, p2, e2 in _ebml_children(b, p, e):
            if cid == 0x1549A966:  # Info
                for iid, p3, e3 in _ebml_children(b, p2, e2):
                    if iid == 0x2AD7B1:
                        scale = int.from_bytes(b[p3:e3], "big")
                    elif iid == 0x4489:
                        duration = struct.unpack(">d" if e3 - p3 == 8 else ">f", b[p3:e3])[0]
            elif cid == 0x1C53BB6B:  # Cues
                for pid, p3, e3 in _ebml_children(b, p2, e2):
                    if pid != 0xBB:
                        continue
                    for tid, p4, e4 in _ebml_children(b, p3, e3):
                        if tid == 0xB3:
                            cues.append(int.from_bytes(b[p4:e4], "big"))
    if not cues or duration is None:
        return None
    return [c * scale // 1000 for c in cues], int(duration * scale / 1000)


def mp4_index(b):
    """Subsegment start times (us) and total duration (us) from an fMP4 init segment's sidx."""
    i = 0
    while i + 8 <= len(b):
        size, kind = struct.unpack_from(">I4s", b, i)
        if size < 8:
            return None
        if kind == b"sidx":
            v = b[i + 8]
            ts = struct.unpack_from(">I", b, i + 16)[0]
            p = i + 20
            ept = struct.unpack_from(">I" if v == 0 else ">Q", b, p)[0]
            p += 8 if v == 0 else 16
            count = struct.unpack_from(">H", b, p + 2)[0]
            p += 4
            starts, t = [], ept
            for k in range(count):
                starts.append(t * 1000000 // ts)
                t += struct.unpack_from(">I", b, p + 12 * k + 4)[0]
            return starts, t * 1000000 // ts
        i += size
    return None


def parse_index(b):
    if b[:4] == b"\x1a\x45\xdf\xa3":
        return "webm", webm_index(b)
    return "mp4", mp4_index(b)

# endregion


def pick_formats(formats, cap, vcodecs):
    """Best SDR video <= cap among vcodecs (codec order breaks ties), original-language audio."""
    def vcodec_rank(f):
        vc = (f.get("vcodec") or "none").lower()
        for n, want in enumerate(vcodecs):
            if vc.startswith({"vp9": ("vp9", "vp09"), "avc1": ("avc1",), "av01": ("av01",)}[want]):
                return n
        return None

    sabr = [f for f in formats if f.get("protocol") == "sabr" and "-" not in f["format_id"]]
    videos = [f for f in sabr if f.get("acodec") in (None, "none") and vcodec_rank(f) is not None
              and (f.get("height") or 0) <= cap and "HDR" not in (f.get("format_note") or "")
              and not (f.get("vcodec") or "").startswith("vp09.02")]
    audios = [f for f in sabr if f.get("vcodec") in (None, "none") and f.get("acodec") not in (None, "none")
              and (f.get("audio_channels") or 2) <= 2]
    if not videos or not audios:
        return None, None
    video = max(videos, key=lambda f: (f.get("height") or 0, f.get("fps") or 0, -vcodec_rank(f), f.get("tbr") or 0))
    top = max(f.get("language_preference") or -1 for f in audios)
    audios = [f for f in audios if (f.get("language_preference") or -1) == top]
    opus = [f for f in audios if (f.get("acodec") or "").startswith("opus")]
    aac = [f for f in audios if (f.get("acodec") or "").startswith("mp4a.40.2")]
    audio = max(opus or aac or audios, key=lambda f: f.get("tbr") or 0)
    return video, audio


class Worker:
    def __init__(self, args):
        self.args = args
        self.dir = args.dir
        self.ahead_us = int(args.ahead * 1e6)
        self.seek_window_us = int(args.seek_window * 1e6)
        self.cond = threading.Condition()
        self.play_us = 0
        self.need_us = None
        self.stop = False
        self.ready = False
        self.index = {}        # "v"/"a" -> (starts_us, total_us)
        self.have = {"v": set(), "a": set()}
        self.fill_from_us = None
        self.head_us = None    # end of the last video fragment in the running fill
        self.streaming = False
        for name in os.listdir(self.dir):
            if name.endswith(".bin") and name[:2] in ("v_", "a_") and name[2:7].isdigit():
                self.have[name[0]].add(int(name[2:7]))

    # region: control from the proxy

    def read_stdin(self):
        for line in sys.stdin:
            try:
                msg = json.loads(line)
            except ValueError:
                continue
            with self.cond:
                if msg.get("stop"):
                    self.stop = True
                if "play" in msg:
                    self.play_us = int(msg["play"])
                if "need" in msg:
                    self.need_us = int(msg["need"])
                self.cond.notify_all()
        with self.cond:
            self.stop = True
            self.cond.notify_all()

    # endregion

    def seq_at(self, t, us):
        starts = self.index[t][0]
        lo, hi = 0, len(starts) - 1
        while lo < hi:
            mid = (lo + hi + 1) // 2
            if starts[mid] <= us:
                lo = mid
            else:
                hi = mid - 1
        return lo + 1

    def on_disk(self, t, seq):
        """The proxy prunes fragments far from the playhead, so the folder is the truth, not self.have."""
        if seq not in self.have[t]:
            return False
        if os.path.exists(os.path.join(self.dir, "%s_%05d.bin" % (t, seq))):
            return True
        self.have[t].discard(seq)
        return False

    def covered(self, us):
        """Whether both tracks' fragments at time us are on disk."""
        return all(self.on_disk(t, self.seq_at(t, us)) for t in ("v", "a"))

    def next_missing_us(self, from_us):
        """First time at or after from_us whose video or audio fragment is missing (None: all there)."""
        starts = self.index["v"][0]
        for i in range(self.seq_at("v", from_us) - 1, len(starts)):
            us = max(starts[i], from_us)
            if not self.covered(us):
                return us
        return None

    def decide(self):
        """After a stream stopped or while idle: where to stream next, or None to wait."""
        need = self.need_us
        if not self.ready:  # no index yet: the first stream (or a restarted worker's) starts where needed
            return need if need is not None else self.args.start_us
        if need is not None and not self.covered(need):
            return need
        self.need_us = None
        start = self.next_missing_us(self.play_us)
        if start is None or start - self.play_us > self.ahead_us // 2:
            return None
        return start

    def should_break(self):
        """Checked between fragments of a running stream: stop it for a seek or for read-ahead."""
        need = self.need_us
        if need is not None and not self.covered(need):
            if need < self.fill_from_us or need > self.head_us + self.seek_window_us:
                return "seek"
        if self.head_us is not None and self.head_us - self.play_us > self.ahead_us:
            return "ahead"
        return None

    def write(self, t, seq, data):
        name = "%s_%s.bin" % (t, "init" if seq is None else "%05d" % seq)
        path = os.path.join(self.dir, name)
        tmp = path + ".part"
        with open(tmp, "wb") as f:
            f.write(data)
        os.replace(tmp, path)

    def run(self):
        a = self.args
        sys.path.insert(0, a.ytdlp_zip)
        import yt_dlp
        from yt_dlp.globals import plugin_dirs
        from yt_dlp.plugins import load_all_plugins
        from yt_dlp.downloader.sabr._fd import SabrFD
        from yt_dlp.downloader.sabr._logger import create_sabrfd_logger
        from yt_dlp.extractor.youtube._streaming.sabr.stream import SabrStream
        from yt_dlp.extractor.youtube._streaming.sabr.models import AudioSelector, VideoSelector
        from yt_dlp.extractor.youtube._streaming.sabr.part import MediaSegmentInitSabrPart, MediaSegmentEndSabrPart

        class Log:
            def debug(self, msg):
                pass

            def info(self, msg):
                pass

            def warning(self, msg, only_once=False):
                say("warning: " + msg)

            def error(self, msg):
                say("error: " + msg)

        plugin_dirs.value = [a.plugins]
        load_all_plugins()
        params = {
            "logger": Log(), "noplaylist": True, "cachedir": False, "quiet": True, "no_warnings": False,
            "js_runtimes": {"deno": {"path": a.deno}},
            "extractor_args": {
                "youtube": {"player_client": ["web"], "formats": ["duplicate"]},
                "youtubepot-bgutilhttp": {"base_url": [a.pot_url]},
            },
        }
        if a.cookies_from_browser:
            browser, _, profile = a.cookies_from_browser.partition(":")  # profile may hold C:\…
            params["cookiesfrombrowser"] = (browser.lower(), profile or None, None, None)
        threading.Thread(target=self.read_stdin, daemon=True).start()
        with yt_dlp.YoutubeDL(params) as ydl:
            t0 = time.monotonic()
            try:
                info = ydl.extract_info(a.url, download=False, process=False)
            except Exception as exc:
                msg = str(exc)
                emit("error", kind="limit" if any(s in msg for s in ACCOUNT_LIMIT) else "extract", msg=msg[:400])
                return 2
            video, audio = pick_formats(info.get("formats") or [], a.max_height, a.vcodec.split(","))
            if not video:
                emit("error", kind="extract", msg="no usable SABR formats")
                return 2
            if (video.get("height") or 0) < a.min_height:
                emit("error", kind="low", msg="best SABR video is %sp (below --min-height %d)"
                     % (video.get("height"), a.min_height))
                return 4
            info["requested_formats"] = [video, audio]
            fd = SabrFD(ydl, ydl.params)
            (client, g), = fd._group_formats_by_client(None, info).items()
            vf = next(f for f in g["formats"] if f["format_type"] == "video")
            af = next(f for f in g["formats"] if f["format_type"] == "audio")
            fmtinfo = {
                "v": {k: video.get(k) for k in ("format_id", "vcodec", "width", "height", "fps", "tbr")},
                "a": {k: audio.get(k) for k in ("format_id", "acodec", "tbr", "language")},
            }
            say("extracted %s in %.1f s: %s %s %sp%s + %s %s" % (
                info.get("id"), time.monotonic() - t0, video["format_id"], video.get("vcodec"), video.get("height"),
                video.get("fps") or "", audio["format_id"], audio.get("acodec")))
            pot = fd._create_pot_callback(g["fetch_po_token_fn"])
            reload_cb = fd._create_reload_callback(g["reload_config_fn"])
            po_token = g["initial_po_token"]
            # SABR contexts (e.g. CONTENT_ADS) the server gave the previous stream. YouTube makes a new
            # stream of a video with ads wait ~4-5 s ("ad backoff") unless it sends these back, as
            # YouTube's own player does: carried over, a seek costs ~0.2 s instead of ~5 s.
            contexts, contexts_to_send = {}, set()
            inits = {}
            for t in ("v", "a"):
                p = os.path.join(self.dir, "%s_init.bin" % t)
                if os.path.exists(p):
                    inits[t] = open(p, "rb").read()
            failures = 0

            while True:
                with self.cond:
                    while not self.stop:
                        start = self.decide()
                        if start is not None:
                            break
                        self.cond.wait(1.0)
                    if self.stop:
                        return 0
                    if self.need_us is not None and start == self.need_us:
                        # A seek: the player is there now, so read-ahead counts from there.
                        self.play_us = start
                        self.need_us = None
                    self.fill_from_us = start
                    self.head_us = start
                emit("fill", from_us=start)
                stream = SabrStream(
                    urlopen=ydl.urlopen, logger=create_sabrfd_logger(ydl, prefix="sabr:stream"),
                    server_abr_streaming_url=g["server_abr_streaming_url"],
                    video_playback_ustreamer_config=g["video_playback_ustreamer_config"],
                    po_token=po_token, client_info=g["client_info"], video_id=g["video_id"],
                    video_selection=VideoSelector(display_name=vf["display_name"], format_ids=[vf["format_id"]]),
                    audio_selection=AudioSelector(display_name=af["display_name"], format_ids=[af["format_id"]]),
                    start_time_ms=start // 1000, pot_callback=pot, reload_callback=reload_cb,
                    retry_sleep_func=retry_sleep)
                stream.processor.sabr_context_updates.update(contexts)
                stream.processor.sabr_contexts_to_send |= contexts_to_send
                bufs = {}
                reason = "end"
                new_frags = 0
                try:
                    for part in stream:
                        if isinstance(part, MediaSegmentInitSabrPart):
                            t = "v" if part.format_selector.display_name == vf["display_name"] else "a"
                            seq = None if part.is_init_segment else part.sequence_number
                            known = t in inits if seq is None else self.on_disk(t, seq)
                            if not known:
                                buf = bufs[(t, seq)] = bytearray()
                                part.register_data_callback(
                                    lambda d, buf=buf: buf.extend(d.data if isinstance(d.data, bytes) else d.data.read()))
                            else:
                                part.register_data_callback(lambda d: None)
                            continue
                        if not isinstance(part, MediaSegmentEndSabrPart):
                            continue
                        t = "v" if part.format_selector.display_name == vf["display_name"] else "a"
                        seq = None if part.is_init_segment else part.sequence_number
                        data = bufs.pop((t, seq), None)
                        if data is not None:
                            self.write(t, seq, data)
                            if seq is None:
                                inits[t] = bytes(data)
                        if seq is None:
                            if not self.ready and "v" in inits and "a" in inits:
                                for k in ("v", "a"):
                                    container, idx = parse_index(inits[k])
                                    if not idx:
                                        emit("error", kind="stream", msg="no index in %s init" % k)
                                        return 2
                                    self.index[k] = idx
                                    fmtinfo[k].update(container=container, starts_us=idx[0], total_us=idx[1])
                                with self.cond:
                                    self.ready = True
                                emit("ready", video=fmtinfo["v"], audio=fmtinfo["a"], client=client)
                            continue
                        with self.cond:
                            self.have[t].add(seq)
                            if t == "v" and self.ready:
                                starts, total = self.index["v"]
                                self.head_us = starts[seq] if seq < len(starts) else total
                        if data is not None:
                            emit("frag", t=t, seq=seq)
                            new_frags += 1
                            failures = 0
                        with self.cond:
                            if self.stop:
                                return 0
                            if self.ready:
                                why = self.should_break()
                                if why:
                                    reason = why
                                    break
                except Exception as exc:  # SabrStreamError, network errors after yt-dlp's own retries
                    failures += 1
                    say("stream from %.1f s failed (%d/%d): %s" % (start / 1e6, failures, a.retries, exc))
                    if failures >= a.retries:
                        emit("error", kind="stream", msg=str(exc)[:400])
                        return 3
                    time.sleep(failures)
                    reason = "retry"
                finally:
                    po_token = stream.processor.po_token or po_token
                    contexts = dict(stream.processor.sabr_context_updates)
                    contexts_to_send = set(stream.processor.sabr_contexts_to_send)
                    stream.close()
                if reason == "ahead":
                    emit("paused")
                elif reason == "end":
                    emit("end")
                    # Stay for seeks into gaps; decide() picks them up. A stream that ended without
                    # anything new would be restarted at the same place forever: count it as a failure.
                    if not new_frags:
                        failures += 1
                        if failures >= a.retries:
                            emit("error", kind="stream", msg="stream from %.1f s delivers nothing new" % (start / 1e6))
                            return 3


def main():
    if WINDOWS:  # pipes to the proxy are UTF-8 (Windows defaults to the ANSI code page)
        for stream in (sys.stdin, sys.stdout, sys.stderr):
            stream.reconfigure(encoding="utf-8", errors="replace")
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("url")
    ap.add_argument("--dir", required=True)
    ap.add_argument("--max-height", type=int, default=1440)
    ap.add_argument("--vcodec", default="vp9,avc1", help="video codecs in order of preference (vp9, avc1, av01)")
    ap.add_argument("--min-height", type=int, default=0,
                    help="give up (error kind 'low') when the best video is below this height")
    ap.add_argument("--start", type=float, default=0, help="seconds")
    ap.add_argument("--ahead", type=float, default=90, help="read-ahead past the newest requested position, seconds")
    ap.add_argument("--seek-window", type=float, default=20,
                    help="a wait for media further than this past the fill head restarts the stream there")
    ap.add_argument("--retries", type=int, default=3, help="consecutive stream failures before giving up")
    ap.add_argument("--deps", default=DEPS)
    ap.add_argument("--pot-url", default="http://127.0.0.1:4416")
    ap.add_argument("--cookies-from-browser", metavar="BROWSER[:PROFILE]",
                    help="sign in with the browser's YouTube cookies (as yt-dlp's option; the proxy passes it "
                         "only after a cookie-less start hit YouTube's sign-in check)")
    a = ap.parse_args()
    a.start_us = int(a.start * 1e6)
    a.ytdlp_zip = os.path.join(a.deps, "sabr-py/yt-dlp.zip")
    a.deno = os.path.join(a.deps, "deno.exe" if WINDOWS else "deno")
    a.plugins = os.path.join(a.deps, "bgutil/server/yt-dlp-plugins")
    os.makedirs(a.dir, exist_ok=True)
    return Worker(a).run()


if __name__ == "__main__":
    sys.exit(main())
