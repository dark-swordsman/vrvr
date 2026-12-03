#!/usr/bin/env python3
"""Probe YouTube's SABR stream for one video with the yt-dlp SABR build as a library.

Research tool for the SABR restream (design notes not published). One YouTube lookup per run,
then one SABR stream per --start, each stopped after --segments video segments.
Saves every fragment as YouTube sent it, plus a timeline log, to --out.

    python3 -I scripts/vrvr-sabr-probe.py URL --out DIR [--max-height 1440] [--start 0 --start 300]

Needs ~/.local/share/vrvr/deps/sabr-py/yt-dlp.zip (the bashonly/yt-dlp@sabr
zipapp; protobug is bundled), deps/deno, and vrvr-pot on 127.0.0.1:4416. No cookies.
"""

import argparse
import json
import os
import sys
import time

DEPS = os.path.expanduser("~/.local/share/vrvr/deps")
sys.path.insert(0, os.path.join(DEPS, "sabr-py/yt-dlp.zip"))

import yt_dlp  # noqa: E402
from yt_dlp.globals import plugin_dirs  # noqa: E402
from yt_dlp.plugins import load_all_plugins  # noqa: E402
from yt_dlp.downloader.sabr._fd import SabrFD  # noqa: E402
from yt_dlp.downloader.sabr._logger import create_sabrfd_logger  # noqa: E402
from yt_dlp.extractor.youtube._streaming.sabr.stream import SabrStream  # noqa: E402
from yt_dlp.extractor.youtube._streaming.sabr.models import AudioSelector, VideoSelector  # noqa: E402
from yt_dlp.extractor.youtube._streaming.sabr.part import (  # noqa: E402
    FormatInitializedSabrPart, MediaSegmentInitSabrPart, MediaSegmentEndSabrPart, MediaSeekSabrPart,
    PoTokenStatusSabrPart)

T0 = time.monotonic()


def now():
    return "%7.3f" % (time.monotonic() - T0)


class Log:
    def __init__(self, path):
        self.f = open(path, "w")

    def _w(self, level, msg):
        line = "%s %s %s" % (now(), level, msg)
        self.f.write(line + "\n")
        self.f.flush()
        if level != "debug" or "sabr" in msg.lower() and ("backoff" in msg.lower() or "wait" in msg.lower()):
            print(line, file=sys.stderr)

    def debug(self, msg):
        self._w("debug", msg)

    def info(self, msg):
        self._w("info", msg)

    def warning(self, msg, only_once=False):
        self._w("warn", msg)

    def error(self, msg):
        self._w("error", msg)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("url")
    ap.add_argument("--out", required=True)
    ap.add_argument("--max-height", type=int, default=1440)
    ap.add_argument("--vcodec", default="vp9", help="vp9, avc1 or av01 prefix")
    ap.add_argument("--acodec", default="opus", help="opus or mp4a prefix")
    ap.add_argument("--start", type=float, action="append", help="seconds; repeatable")
    ap.add_argument("--segments", type=int, default=4, help="video segments per start")
    ap.add_argument("--carry-context", action="store_true",
                    help="give each new stream the SABR contexts (e.g. ads) and PO token the previous one ended with")
    args = ap.parse_args()
    starts = args.start or [0]
    os.makedirs(args.out, exist_ok=True)
    log = Log(os.path.join(args.out, "probe.log"))

    plugin_dirs.value = [os.path.join(DEPS, "bgutil/server/yt-dlp-plugins")]
    load_all_plugins()
    vprefixes = ("vp9", "vp09") if args.vcodec == "vp9" else (args.vcodec,)
    params = {
        "logger": log, "verbose": True, "noplaylist": True, "cachedir": False,
        "js_runtimes": {"deno": {"path": os.path.join(DEPS, "deno")}},
        "extractor_args": {
            "youtube": {"sabr_log_level": [os.environ.get("SABR_LOG", "debug")], "player_client": ["web"], "formats": ["duplicate"]},
            "youtubepot-bgutilhttp": {"base_url": ["http://127.0.0.1:4416"]},
        },
    }
    with yt_dlp.YoutubeDL(params) as ydl:
        t = time.monotonic()
        info = ydl.extract_info(args.url, download=False, process=False)
        log.info("extract: %.1f s" % (time.monotonic() - t))
        table = []
        for f in info["formats"]:
            table.append({k: f.get(k) for k in ("format_id", "protocol", "ext", "vcodec", "acodec", "height",
                                                 "fps", "tbr", "language", "language_preference",
                                                 "format_note", "container", "dynamic_range")})
            table[-1]["sabr_client"] = (f.get("_sabr_config") or {}).get("client_name")
        with open(os.path.join(args.out, "formats.json"), "w") as fh:
            json.dump({"id": info["id"], "duration": info.get("duration"), "formats": table}, fh, indent=1)
        sabr = [f for f in info["formats"] if f.get("protocol") == "sabr"]
        log.info("sabr formats: %d of %d" % (len(sabr), len(info["formats"])))
        videos = [f for f in sabr if (f.get("vcodec") or "none").startswith(vprefixes)
                  and (f.get("height") or 0) <= args.max_height and (f.get("dynamic_range") or "SDR") == "SDR"]
        audios = [f for f in sabr if (f.get("acodec") or "none").startswith(args.acodec)
                  and f.get("vcodec") == "none" and "-" not in f["format_id"]]  # no DRC / voice-boosted
        if not videos or not audios:
            sys.exit("no matching SABR formats; see formats.json")
        top = max(f.get("language_preference") or -1 for f in audios)
        req = [max(videos, key=lambda f: ((f.get("height") or 0), f.get("fps") or 0, f.get("tbr") or 0)),
               max((f for f in audios if (f.get("language_preference") or -1) == top),
                   key=lambda f: f.get("tbr") or 0)]
        info["requested_formats"] = req
        log.info("chosen: " + " + ".join("%s %s %s %sp" % (f["format_id"], f.get("ext"), f.get("vcodec") if
                 f.get("vcodec") != "none" else f.get("acodec"), f.get("height")) for f in req))

        fd = SabrFD(ydl, ydl.params)
        groups = fd._group_formats_by_client(None, info)
        (client, g), = groups.items()
        log.info("sabr client: %s, po_token: %s" % (client, bool(g["initial_po_token"])))
        vf = next(f for f in g["formats"] if f["format_type"] == "video")
        af = next(f for f in g["formats"] if f["format_type"] == "audio")

        timeline = []
        carried = None
        for start in starts:
            label = "start_%d" % start
            d = os.path.join(args.out, label)
            os.makedirs(d, exist_ok=True)
            vsel = VideoSelector(display_name=vf["display_name"], format_ids=[vf["format_id"]])
            asel = AudioSelector(display_name=af["display_name"], format_ids=[af["format_id"]])
            stream = SabrStream(
                urlopen=ydl.urlopen, logger=create_sabrfd_logger(ydl, prefix="sabr:stream"),
                server_abr_streaming_url=g["server_abr_streaming_url"],
                video_playback_ustreamer_config=g["video_playback_ustreamer_config"],
                po_token=g["initial_po_token"], video_selection=vsel, audio_selection=asel,
                start_time_ms=int(start * 1000), client_info=g["client_info"], video_id=g["video_id"],
                pot_callback=fd._create_pot_callback(g["fetch_po_token_fn"]),
                reload_callback=fd._create_reload_callback(g["reload_config_fn"]))
            if args.carry_context and carried:
                stream.processor.sabr_context_updates.update(carried[0])
                stream.processor.sabr_contexts_to_send |= carried[1]
                stream.processor.po_token = carried[2] or stream.processor.po_token
                log.info("[%s] carried contexts %s" % (label, sorted(carried[0])))
            bufs, vcount, t = {}, 0, time.monotonic()
            log.info("[%s] stream start" % label)

            def on_data(part, bufs=bufs):
                key = (part.format_selector.display_name, part.sequence_number, part.is_init_segment)
                data = part.data if isinstance(part.data, bytes) else part.data.read()
                bufs.setdefault(key, bytearray()).extend(data)

            try:
                for part in stream:
                    kind = type(part).__name__
                    if isinstance(part, MediaSegmentInitSabrPart):
                        part.register_data_callback(on_data)
                        ev = {"t": round(time.monotonic() - t, 3), "label": label, "ev": "init",
                              "fmt": part.format_selector.display_name, "seq": part.sequence_number,
                              "is_init": part.is_init_segment, "start_ms": part.start_time_ms,
                              "dur_ms": part.duration_ms, "dur_est": part.duration_estimated,
                              "len": part.content_length, "total": part.total_segments,
                              "player_ms": part.player_time_ms}
                        timeline.append(ev)
                        log.info("[%s] %s" % (label, json.dumps(ev)))
                    elif isinstance(part, MediaSegmentEndSabrPart):
                        key = (part.format_selector.display_name, part.sequence_number, part.is_init_segment)
                        data = bufs.pop(key, b"")
                        is_video = part.format_selector.display_name == vf["display_name"]
                        name = "%s_%s.bin" % ("v" if is_video else "a",
                                              "init" if part.is_init_segment else "%05d" % part.sequence_number)
                        with open(os.path.join(d, name), "wb") as fh:
                            fh.write(data)
                        timeline.append({"t": round(time.monotonic() - t, 3), "label": label, "ev": "end",
                                         "file": name, "bytes": len(data)})
                        if is_video and not part.is_init_segment:
                            vcount += 1
                            if vcount >= args.segments:
                                break
                    else:
                        ev = {"t": round(time.monotonic() - t, 3), "label": label, "ev": kind}
                        if isinstance(part, MediaSeekSabrPart):
                            ev["reason"] = part.reason.name
                        if isinstance(part, PoTokenStatusSabrPart):
                            ev["status"] = part.status.name
                        if isinstance(part, FormatInitializedSabrPart):
                            ev["fmt"] = part.format_selector.display_name
                        timeline.append(ev)
                        log.info("[%s] %s" % (label, json.dumps(ev)))
            finally:
                carried = (dict(stream.processor.sabr_context_updates), set(stream.processor.sabr_contexts_to_send),
                           stream.processor.po_token)
                stream.close()
            log.info("[%s] %d video segments in %.1f s" % (label, vcount, time.monotonic() - t))
        with open(os.path.join(args.out, "timeline.json"), "w") as fh:
            json.dump(timeline, fh, indent=1)


if __name__ == "__main__":
    main()
