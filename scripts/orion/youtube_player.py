"""Dedicated desktop companion for YouTube and VK Music."""
import argparse
import base64
import contextlib
import time
from concurrent.futures import ThreadPoolExecutor
import threading
import queue
from firefox_player import Firefox
from vk_player import visit_music
import http.client
import imageio_ffmpeg
import json
from pathlib import Path
import re
import subprocess
import sys

ADDONS = {"uBlock0@raymondhill.net", "sponsorBlocker@ajay.app"}
PAUSE_SECONDS = 20 * 60
BRIDGE = "/data/opt/quasar-bridge/app/bin/quasar-bridge"


def check_profile(root):
    data = json.loads((root / "profile/extensions.json").read_text(encoding="utf-8"))
    active = {x["id"] for x in data["addons"] if x.get("active") and not x.get("appDisabled")}
    if not ADDONS.issubset(active) or not all((root / p).is_file() for p in ("core/firefox.exe", "driver/geckodriver.exe")):
        raise RuntimeError("Dedicated Firefox or required extensions unavailable")


def find_video(query):
    if (not isinstance(query, str) or not 1 <= len(query.strip()) <= 160
            or not query.isprintable() or any(c in query for c in "/:\\")):
        raise ValueError("Invalid search text")
    # Metadata only. No account, cookies, audio extraction or custom URL.
    result = subprocess.run(
        [sys.executable, "-m", "yt_dlp", "--ignore-config", "--no-cache-dir",
         "--no-plugin-dirs", "--flat-playlist", "--simulate", "--playlist-end", "1",
         "--socket-timeout", "4", "--extractor-retries", "0", "--retries", "0",
         "--print", "%(id)s", "--", "ytsearch1:" + query],
        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL,
        creationflags=subprocess.CREATE_NO_WINDOW,
        timeout=9, check=True, encoding="utf-8")
    video = result.stdout.strip()
    if not re.fullmatch(r"[a-zA-Z0-9_-]{11}", video):
        raise ValueError("No matching YouTube ID")
    return "https://www.youtube.com/watch?v=" + video


class Desktop:
    """Owns only the Firefox instance launched for this request."""

    def __init__(self, root, pipe, probe):
        self.root, self.pipe, self.probe = root, pipe, probe
        self.browser = self.encoder = self.reader = self.worker = None
        self.writes = threading.Lock()
        self.stopped = threading.Event()
        self.ready = threading.Event()
        self.claimed = threading.Event()
        self.idle_lock = threading.Lock()
        self.idle = self.expiry = None

    def send(self, line):
        with self.writes:
            print(line, file=self.pipe, flush=True)

    def expire(self, browser):
        with self.idle_lock:
            if self.idle is browser:
                self.idle = self.expiry = None
                browser.close()

    def take_idle(self, video):
        with self.idle_lock:
            browser = self.idle
            if self.expiry:
                self.expiry.cancel()
            self.idle = self.expiry = None
            if browser:
                if video and browser.video == video:
                    return browser
                browser.close()
        return None

    def close_idle(self, video):
        if not isinstance(video,str) or not re.fullmatch(r"[a-zA-Z0-9_-]{11}",video):
            raise ValueError("Invalid video ID")
        with self.idle_lock:
            if self.idle and self.idle.video == video:
                self.expiry.cancel()
                self.idle.close()
                self.idle = self.expiry = None

    @staticmethod
    def new_encoder():
        # Encoded audio arrives over a private pipe. No sound card, microphone
        # or system mixer is opened by the companion.
        return subprocess.Popen(
            [imageio_ffmpeg.get_ffmpeg_exe(), "-nostdin", "-loglevel", "error",
             "-f","ogg","-probesize","4096","-analyzeduration","0","-i","pipe:0",
             "-vn","-ar","44100","-ac","2","-codec:a","libmp3lame",
             "-b:a","192k","-id3v2_version","0","-map_metadata","-1","-write_xing","0","-flush_packets","1","-f","mp3","pipe:1"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            creationflags=subprocess.CREATE_NO_WINDOW)

    def open(self, query=None, *, video=None, position=None, vk=None, mode="", index=None):
        if (mode or index is not None) and not vk:
            raise ValueError("Invalid source")
        if vk:
            mode = mode or "track"
            if mode not in ("track", "search", "album", "library", "library_album") or query is not None:
                raise ValueError("Invalid VK mode")
        if video is not None:
            if (query is not None or not isinstance(video,str) or not re.fullmatch(r"[a-zA-Z0-9_-]{11}",video)
                    or type(position) not in (int,float) or not 0 <= position < 604800):
                raise ValueError("Invalid playback bookmark")
        if self.browser or self.worker:
            self.stop()
        check_profile(self.root)
        begin = time.monotonic()
        self.browser = self.take_idle(video)
        if self.browser and (self.browser.vk != vk or self.browser.mode != mode):
            self.browser.close()
            self.browser = None
        if self.browser:
            restored = False
            with contextlib.suppress(ValueError, OSError, RuntimeError, http.client.HTTPException):
                restored = self.browser.restore(position)
            if not restored:
                self.browser.close()
                self.browser = None
        warm = self.browser is not None
        if not self.browser:
            self.browser = Firefox(self.root, self.probe)
            with ThreadPoolExecutor(max_workers=1) as pool:
                search = None if self.probe or video or vk else pool.submit(find_video, query)
                self.browser.warm()
                if vk:
                    visit_music(self.browser, vk, position, mode, (index or 0) if video else None)
                    self.browser.last_index = self.browser.index
                elif video:
                    self.browser.visit("https://www.youtube.com/watch?v="+video,position)
                else:
                    self.browser.visit("" if self.probe else search.result())
        check_profile(self.root)
        self.stopped = threading.Event()
        self.ready = threading.Event()
        self.claimed = threading.Event()
        self.encoders = queue.Queue()
        self.capturing = False
        self.finished = threading.Event()
        self.encoder = self.new_encoder()
        self.reader = threading.Thread(target=self.read_tab, args=(self.browser,self.encoder), daemon=True)
        self.worker = threading.Thread(target=self.pump, args=(self.encoder, warm or bool(vk)), daemon=True)
        self.reader.start()
        self.worker.start()
        # The station times out on an HTTP response without audio. Hold the
        # handoff until Firefox has decoded media and we have a short pre-roll.
        while not self.ready.wait(.1):
            if self.finished.is_set() or time.monotonic() - begin > 19:
                raise RuntimeError("No audio ready")
        print("MP3 ready in %.2fs" % (time.monotonic()-begin), flush=True)

    def start(self):
        if not self.worker or not self.ready.is_set():
            raise RuntimeError("No preloaded audio")
        self.capturing = True
        self.claimed.set()

    def read_tab(self, browser, encoder):
        try:
            for packet in browser.packets(self.stopped):
                if self.stopped.is_set():
                    break
                if packet is None:
                    # Each new MediaRecorder has a new Ogg logical stream.
                    # Drain the previous encoder; keep the HTTP/MP3 stream.
                    encoder.stdin.close()
                    encoder = self.new_encoder()
                    self.encoder = encoder
                    self.encoders.put(encoder)
                else:
                    encoder.stdin.write(packet)
                    encoder.stdin.flush()
        except (ValueError, KeyError, OSError, RuntimeError, http.client.HTTPException):
            if not self.stopped.is_set():
                print("No player audio. Check account or media availability.", flush=True)
        finally:
            with contextlib.suppress(ValueError, OSError):
                encoder.stdin.close()
            self.encoders.put(None)

    def pump(self, encoder, warm=False):
        volume = 0
        try:
            while encoder is not None:
                data = encoder.stdout.read(8192 if warm else 32768)
                if data:
                    self.ready.set()
                    if not self.claimed.wait(13) or self.stopped.is_set():
                        return
                while data and not self.stopped.is_set():
                    volume += len(data)
                    for i in range(0,len(data),4096):
                        self.send("audio " + base64.b64encode(data[i:i+4096]).decode("ascii"))
                    data = encoder.stdout.read(4096)
                encoder.stdout.close()
                if self.stopped.is_set():
                    break
                encoder.wait(timeout=2)
                encoder = self.encoders.get(timeout=18)
                warm = True
        except (BrokenPipeError, OSError, ValueError, queue.Empty, subprocess.TimeoutExpired):
            return
        finally:
            self.finished.set()
            if self.capturing:
                with contextlib.suppress(BrokenPipeError, OSError, ValueError):
                    self.send("end")
            print("Stream ended, bytes:", volume, flush=True)

    def stop(self, allow_idle=False):
        self.take_idle(None)
        self.stopped.set()
        self.claimed.set()
        if self.encoder and self.encoder.poll() is None:
            self.encoder.terminate()
            self.encoder.wait(timeout=3)
        if self.reader:
            self.reader.join(timeout=4)
        if self.worker:
            self.worker.join(timeout=3)
        if (allow_idle and self.browser and self.reader and not self.reader.is_alive()
                and time.monotonic() < self.browser.park_until):
            with contextlib.suppress(ValueError, OSError, RuntimeError, http.client.HTTPException):
                if self.browser.suspend():
                    with self.idle_lock:
                        self.idle = self.browser
                        self.expiry = threading.Timer(PAUSE_SECONDS, self.expire, args=(self.browser,))
                        self.expiry.daemon = True
                        self.expiry.start()
                        self.browser = None
        if self.browser:
            self.browser.close()
        self.browser = self.encoder = self.worker = self.reader = None


def run(args):
    check_profile(args.player)
    if args.check:
        find_video("Big Buck Bunny Blender Foundation")
        print("Firefox, extensions and YouTube search OK. Playback not started.")
        return
    if not args.host or not re.fullmatch(r"[a-zA-Z0-9_.]+", args.host):
        raise ValueError("Supply the local speaker hostname or address")
    if not args.key:
        raise ValueError("Supply the SSH key path")
    cmd = [args.ssh, "-T", "-p", str(args.port), "-i", str(args.key),
           "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "IdentitiesOnly=yes",
           "-o", "ClearAllForwardings=yes", "-o", "ServerAliveInterval=20",
           "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=8",
           "root@" + args.host, BRIDGE + " -youtube-relay"]
    # Retry only an established relay's application error. A user stopping
    # ssh, loss of pairing, failed startup or logout must remain final.
    for attempt in range(3):
        code = paired_session(args, cmd)
        if code != 1 or args.tone_test or args.pair_test:
            return
        if attempt < 2:
            print("Relay ended unexpectedly, reconnecting.", flush=True)
            time.sleep(1 + attempt)
    raise RuntimeError("The station relay repeatedly stopped")


def paired_session(args, cmd):
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          encoding="utf-8", bufsize=1) as proc:
        desktop = Desktop(args.player, proc.stdin, args.tone_test)
        try:
            if proc.stdout.readline(128).strip() != "ready":
                raise RuntimeError("Relay unavailable or another player is running")
            print("YouTube ready. Ctrl+C to disconnect.", flush=True)
            if args.pair_test:
                return
            while line := proc.stdout.readline(2048):
                try:
                    obj = json.loads(line)
                    if isinstance(obj, dict) and list(obj) == ["query"]:
                        desktop.open(obj["query"])
                        desktop.send("opened")
                    elif isinstance(obj, dict) and obj.get("vk") and set(obj) <= {"vk", "mode", "index", "video", "position"}:
                        desktop.open(**obj)
                        desktop.send("opened")
                    elif isinstance(obj,dict) and set(obj)=={"close_video"}:
                        desktop.close_idle(obj["close_video"])
                        desktop.send("closed")
                    elif isinstance(obj,dict) and set(obj)=={"video","position"}:
                        desktop.open(video=obj["video"],position=obj["position"])
                        desktop.send("opened")
                    elif isinstance(obj,dict) and set(obj)=={"seek","id"}:
                        def response(status,request_id=obj["id"]):
                            body=status if isinstance(status,dict) else {"status":status}
                            desktop.send("result "+json.dumps({**body,"id":request_id},ensure_ascii=False))
                        if desktop.browser and desktop.worker:
                            desktop.browser.seek(obj["seek"],response)
                        else:
                            response("offline")
                    elif obj == {"capture": True}:
                        desktop.start()
                    elif obj == {"stop": True}:
                        desktop.stop(allow_idle=True)
                        if args.tone_test:
                            return
                    else:
                        raise ValueError("Invalid request")
                except (ValueError, OSError, RuntimeError, KeyError, http.client.HTTPException, subprocess.SubprocessError):
                    desktop.stop()
                    desktop.send("failed")
                    print("Could not open requested media.", flush=True)
        finally:
            desktop.stop()
            proc.stdin.close()
            try:
                proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                proc.terminate()
        return proc.returncode


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--player", required=True, type=Path)
    p.add_argument("--ssh", default="ssh")
    p.add_argument("--key", type=Path)
    p.add_argument("--host")
    p.add_argument("--port", type=int, default=2222)
    p.add_argument("--tone-test", action="store_true", help="use only local test-player.html, never a live video")
    p.add_argument("--check", action="store_true")
    p.add_argument("--pair-test", action="store_true")
    try:
        run(p.parse_args())
    except KeyboardInterrupt:
        pass
