"""Short-lived source selection on the speaker. Only private pipes carry results."""
import io
import json
import math
import re
import sys
import urllib.parse
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from timeline import Timeline, STAMP, sponsor_data

ID = re.compile(r"[0-9A-Za-z_-]{11}")


def needs_login(error):
    # Return only a fixed error code. Provider errors can contain private URLs.
    message = str(error).casefold()
    return any(s in message for s in ("sign in to confirm", "login required",
                                      "please sign in", "sign in to view",
                                      "sign in if", "not a bot"))


class Quiet:
    def debug(self, msg):
        pass
    warning = error = debug


def javascript():
    # Entirely local installation. Do not fetch code at runtime.
    runtime = Path(__file__).resolve().parent / "js"
    if not (runtime / "qjs").is_file() or not (runtime / "yt_dlp_ejs").is_dir():
        return {}
    if str(runtime) not in sys.path:
        sys.path.append(str(runtime))
    return {"quickjs": {"path": str(runtime / "qjs")}}


def resolve(req):
    engines = javascript()
    from yt_dlp import YoutubeDL
    query = req.get("query", "")
    video = req.get("id", "")
    if not video and (not 0 < len(query) <= 160 or not query.isprintable()
                      or any(c in query for c in "/:\\")):
        raise ValueError()
    settings = dict(quiet=True, logger=Quiet(), cachedir=False, noplaylist=True,
                    skip_download=True, simulate=True, socket_timeout=5,
                    retries=0, extractor_retries=0, js_runtimes=engines,
                    format="bestaudio[protocol=https][ext=webm][acodec=opus]/bestaudio[protocol=https][ext=m4a]")
    choices = []
    if not video:
        with YoutubeDL({**settings, "extract_flat": True, "playlistend": 6}) as y:
            found = y.extract_info("ytsearch6:" + query, download=False)
            choices = [e["id"] for e in found["entries"] if e and ID.fullmatch(e.get("id", ""))
                       and not e.get("is_live")][:6]
        video = choices[0]
    if not ID.fullmatch(video):
        raise ValueError()
    watch = "https://www.youtube.com/watch?v=" + video
    # The optional user-provided YouTube file lives in a private pipe.
    # No account data for searches, SponsorBlock or media conversion.
    session = req.pop("session", "")
    if session:
        settings["cookiefile"] = io.StringIO(session)
    with ThreadPoolExecutor(1) as pool, YoutubeDL(settings) as y:
        if session and not y.get_info_extractor("Youtube").is_authenticated:
            return {"failure":"login"}
        segments = pool.submit(sponsor_data, watch)
        v = y.extract_info(watch, download=False)
        duration = int(v.get("duration") or 0)
        url = urllib.parse.urlsplit(v["url"])
        if (v["id"] != video or v.get("availability") != "public" or
                v.get("is_live") or not 1 <= duration <= 21600 or
                v.get("has_drm") or v["vcodec"] != "none" or
                url.scheme != "https" or not url.hostname.endswith(".googlevideo.com")
                or v["ext"] not in ("webm", "m4a")):
            raise ValueError()
        lines = []
        for c in (v.get("chapters") or [])[:160]:
            t = int(c["start_time"])
            lines.append(f'{t//3600}:{t//60%60:02d}:{t%60:02d} {c["title"][:125]}')
        lines.extend(s for s in (v.get("description") or "").splitlines()
                     if len(s) <= 180 and STAMP.search(s))
        data = segments.result()
        tl = Timeline(duration, lines[:160], data)
        return dict(id=video, ids=choices, url=v["url"], duration=duration,
                    title=v["title"][:160], artist=(v.get("channel") or "")[:160],
                    kind=v["ext"], marks=[[m.start,m.title] for m in tl.marks[:160]],
                    highlights=tl.highlights[:100],
                    skips=[[s.start,s.end] for s in tl.skip[:160]])


def seek(req):
    from timeline import Mark, Segment
    tl = Timeline(req["duration"])
    tl.marks = [Mark(*a) for a in req["marks"]]
    tl.skip = [Segment(a,b,"skip") for a,b in req["skips"]]
    tl.highlights = req["highlights"]
    action, pos = tl.choose(req["text"], req["at"])
    if action == "moved" and math.isfinite(pos):
        return {"action": action, "at": pos}
    return {"action": action}


if __name__ == "__main__":
    try:
        req = json.loads(sys.stdin.buffer.read(160000))
        result = seek(req) if req.get("op") == "seek" else resolve(req)
        print(json.dumps(result, ensure_ascii=False, allow_nan=False, separators=(",",":")))
    except Exception as error:
        if needs_login(error):
            print('{"failure":"login"}')
        else:
            sys.exit(1)
