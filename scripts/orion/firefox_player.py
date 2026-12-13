"""Route only a muted media element to a pipe. No sound device access."""
import base64
import contextlib
import http.client
import json
import os
import re
import socket
import subprocess
import time

# Only the player tab is visited. No access to cookies, history or login forms.
PULL = r"""
const probe = arguments[0];
if (probe ? location.protocol !== 'file:' :
    (location.origin !== 'https://www.youtube.com' || location.pathname !== '/watch')) return null;
const el = document.querySelector(probe ? 'audio' : 'video.html5-main-video');
if (!el || el.readyState < 1) return null;
if (el.mediaKeys) return {error:true};
el.muted = true;
if (!window.orionPipe || window.orionPipe.el !== el) {
  const captured = el.captureStream ? el.captureStream() : el.mozCaptureStream();
  const tracks = captured.getAudioTracks();
  if (!tracks.length) return null;
  const source = new MediaStream(tracks);
  const rec = new MediaRecorder(source,{mimeType:"audio/ogg;codecs=opus", audioBitsPerSecond:160000});
  const pipe = window.orionPipe = {el,rec,queue:[],done:false,error:false,track:tracks[0]};
  rec.ondataavailable = async event => {
    const data = new Uint8Array(await event.data.arrayBuffer());
    if (pipe.queue.length >= 32 || data.length > 128000) {pipe.error=true;return}
    let s = "";
    for(let i=0;i<data.length;i+=8192) s+=String.fromCharCode(...data.subarray(i,i+8192));
    if (s.length) pipe.queue.push(btoa(s));
  };
  rec.onerror=()=>{pipe.error=true};
  rec.onstop=()=>{pipe.done=true};
  rec.start(160);
  el.addEventListener("ended",()=>{if(rec.state==="recording")rec.stop()},{once:true});
  el.addEventListener("volumechange",()=>{if(!el.muted)el.muted=true});
  pipe.lastPlay = 0;
  pipe.attempts = 0;
}
const p=window.orionPipe;
// Some pages replace the initial source or pause at the first frame.
// Retry the ordinary play action only during startup of accessible media.
if (el.paused && !el.ended && el.readyState >= 2 && el.currentTime < 8 &&
    p.attempts < 4 && (p.attempts===0 || performance.now()-p.lastPlay > 650) &&
    !document.querySelector("ytd-player-error-message-renderer, .ytp-error, [role=dialog][aria-modal=true]")) {
  p.lastPlay = performance.now();
  p.attempts++;
  el.play().catch(()=>{if(p.attempts>=4) p.error=true});
}
return {data:p.queue.splice(0,8),done:p.done,error:p.error,muted:el.muted,
        active:!el.paused && el.currentTime>0 && !p.track.muted};
"""


def local_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Firefox:
    def __init__(self, root, probe=False):
        self.root, self.probe = root, probe
        self.proc = self.session = None
        self.port = local_port()

    def request(self, method, path, body=None, timeout=3):
        data = json.dumps(body).encode() if body is not None else None
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=timeout)
        try:
            conn.request(method, path, data, {"Content-Type":"application/json"})
            res = conn.getresponse()
            result = json.loads(res.read(2_000_000))
            if res.status != 200:
                raise RuntimeError("Firefox driver HTTP %s" % res.status)
            return result["value"]
        finally:
            conn.close()

    def warm(self):
        driver = self.root / "driver/geckodriver.exe"
        transport = local_port()
        while transport == self.port:
            transport = local_port()
        self.proc = subprocess.Popen(
            [str(driver),"--host","127.0.0.1","--port",str(self.port),
             "--marionette-port",str(transport),"--log","fatal"],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            creationflags=subprocess.CREATE_NO_WINDOW,
            env={**{k:v for k,v in os.environ.items() if k not in ("SSH_AUTH_SOCK","SSH_AGENT_PID")},
                 "MOZ_HEADLESS":"1","MOZ_CRASHREPORTER_DISABLE":"1"})
        for _ in range(60):
            try:
                if self.proc.poll() is not None:
                    raise RuntimeError("Firefox driver exited")
                if self.request("GET","/status")["ready"]:
                    break
            except OSError:
                time.sleep(.04)
        else:
            raise RuntimeError("Firefox driver is not ready")
        opts = {"binary":str(self.root / "core/firefox.exe"),
                "args":["-headless","-no-remote","-profile",str(self.root / "profile")],
                "prefs":{"media.volume_scale":"0.0","media.autoplay.default":1,
                         "media.autoplay.allow-muted":True,"dom.webnotifications.enabled":False,
                         "dom.push.enabled":False,"dom.disable_open_during_load":True,
                         "media.hardwaremediakeys.enabled":False,
                         "browser.shell.checkDefaultBrowser":False,
                         "browser.sessionstore.resume_from_crash":False}}
        info = self.request("POST","/session",{"capabilities":{"alwaysMatch":{
            "browserName":"firefox","pageLoadStrategy":"none","moz:firefoxOptions":opts}}},timeout=14)
        self.session = "/session/" + info["sessionId"]
        if not info["capabilities"].get("moz:headless"):
            raise RuntimeError("Refusing non-headless session")

    def visit(self, url):
        if self.probe:
            url = (self.root / "test-player.html").as_uri()
        elif not re.fullmatch(r"https://www\.youtube\.com/watch\?v=[a-zA-Z0-9_-]{11}",url):
            raise ValueError("Invalid media URL")
        self.request("POST",self.session+"/url",{"url":url})

    def open(self, url):
        self.warm()
        self.visit(url)

    def packets(self, stop):
        deadline = time.monotonic() + 22
        while not stop.is_set() and time.monotonic() < deadline:
            value = self.request("POST",self.session+"/execute/sync",{"script":PULL,"args":[self.probe]})
            if value:
                if value.get("error") or not value.get("muted"):
                    raise RuntimeError("No accessible muted player")
                if value.get("active"):
                    deadline = time.monotonic() + 15
                for packet in value.get("data", []):
                    yield base64.b64decode(packet, validate=True)
                if value.get("done"):
                    return
            stop.wait(.09)
        if not stop.is_set():
            raise RuntimeError("No playback from YouTube")

    def close(self):
        if self.session:
            with contextlib.suppress(Exception):
                self.request("DELETE",self.session,timeout=5)
            self.session = None
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            self.proc.wait(timeout=3)
        self.proc = None
