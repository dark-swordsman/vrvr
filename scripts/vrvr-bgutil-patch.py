#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
# This file is GPL-3.0 (not MIT like the rest of the repo): it carries snippets of
# bgutil-ytdlp-pot-provider (GPL-3.0, https://github.com/Brainicism/bgutil-ytdlp-pot-provider).
"""Patch bgutil's PO token server so its YouTube homepage fetch survives big headers.

Since 2026-12-01 www.youtube.com answers with a ~13 KB `connection-allowlist-report-only`
header (~18 KB of headers in total). bgutil fetches the homepage with axios on Node's
http parser, which caps headers at 16 KB (HPE_HEADER_OVERFLOW); deno ignores both
--max-http-header-size and axios' maxHeaderSize. The homepage challenge then fails,
bgutil falls back to the webpage challenge, and YouTube rejects the resulting tokens
("GVS PO Token ... invalid"), so SABR restreams stall.

The patch keeps the axios fetch and, when it throws, retries with deno's native
fetch (no header limit). The native fetch ignores bgutil's per-request proxy; we
don't use one.

Usage: vrvr-bgutil-patch.py [path/to/bgutil/server/build/session_manager.js]
       vrvr-bgutil-patch.py path/to/bgutil/server/src/session_manager.ts   (source, run by deno directly)
Idempotent; keeps the unpatched file as session_manager.js.orig.
Revert: mv session_manager.js.orig session_manager.js; systemctl --user restart vrvr-pot
"""
import os
import sys

MARK = "PATCH(vrc 2026-12-01)"
DEFAULT = os.path.expanduser(
    "~/.local/share/vrvr/deps/bgutil/server/build/session_manager.js")

CALL_OLD = 'const pageResponse = await potCtx.fetch("https://www.youtube.com", {'
CALL_NEW = 'const pageResponse = await this.fetchHomepage(potCtx, "https://www.youtube.com", {'
METHOD_ANCHORS = ("    async getChallengeFromHomepage(potCtx) {",  # build/*.js
                  "    private async getChallengeFromHomepage(")   # src/*.ts
METHOD = f"""    // {MARK}: YouTube's homepage headers outgrew Node's 16 KB parser limit
    // (HPE_HEADER_OVERFLOW); retry with deno's native fetch. See scripts/vrvr-bgutil-patch.py.
    async fetchHomepage(potCtx{{ANY}}, url{{ANY}}, options{{ANY}}) {{
        try {{
            return await potCtx.fetch(url, options);
        }}
        catch (e) {{
            const err{{ANY}} = e;
            this.logger.warn(`homepage-challenge: axios fetch failed (${{err?.cause?.message ?? err?.message}}), retrying with native fetch`);
            const r = await globalThis.fetch(url, {{ method: options?.method, headers: options?.headers }});
            const body = await r.text();
            return {{ ok: r.ok, status: r.status, text: async () => body, json: async () => JSON.parse(body) }};
        }}
    }}
"""


# Patch 2: at most one fresh token challenge a minute. yt-dlp asks for a fresh token
# (bypass_cache) on every retry after YouTube rejects one, and each fresh token is a full round
# with YouTube (homepage, BotGuard script, GenerateIT): once a second while a stream retries,
# which looks like a bot to YouTube. Within a minute of the last fresh one, the cached token is
# returned instead (a new one wouldn't fare better that soon).
MARK2 = "PATCH(vrvr throttle 2026-12-03)"
THROTTLE_ANCHOR = "    ): Promise<YoutubeSessionData> {\n        this.cleanupCaches();\n"  # src/*.ts only
THROTTLE = THROTTLE_ANCHOR + f"""        // {MARK2}: at most one fresh challenge a minute (scripts/vrvr-bgutil-patch.py)
        if (bypassCache) {{
            const self = this as any;
            const since = Date.now() - (self.vrvrLastFresh ?? 0);
            if (since < 60000) {{
                this.logger.warn(`Fresh token asked again ${{Math.round(since / 1000)}} s after the last; reusing the cached one (at most one fresh challenge a minute)`);
                bypassCache = false;
            }} else {{
                self.vrvrLastFresh = Date.now();
            }}
        }}
"""


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else DEFAULT
    src = open(path, encoding="utf-8").read()
    orig = src
    if MARK in src:
        print(f"bgutil patch: homepage fetch already applied ({path})")
    else:
        anchor = next((a for a in METHOD_ANCHORS if src.count(a) == 1), None)
        if src.count(CALL_OLD) != 1 or not anchor:
            print(f"bgutil patch: code not found, bgutil changed; check {path} by hand", file=sys.stderr)
            return 1
        method = METHOD.replace("{ANY}", ": any" if path.endswith(".ts") else "")
        src = src.replace(CALL_OLD, CALL_NEW).replace(anchor, method + anchor)
    if path.endswith(".ts"):
        if MARK2 in src:
            print(f"bgutil patch: throttle already applied ({path})")
        elif src.count(THROTTLE_ANCHOR) != 1:
            print(f"bgutil patch: generatePoToken not found, bgutil changed; check {path} by hand", file=sys.stderr)
            return 1
        else:
            src = src.replace(THROTTLE_ANCHOR, THROTTLE)
    if src != orig:
        if not os.path.exists(path + ".orig"):
            open(path + ".orig", "w", encoding="utf-8").write(orig)
        open(path, "w", encoding="utf-8").write(src)
        print(f"bgutil patch: applied ({path}); restart vrvr-pot")
    return 0


if __name__ == "__main__":
    sys.exit(main())
