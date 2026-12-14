"""Route only a muted media element to a pipe. No sound device access."""
import base64
import random
from vk_player import invoke, change_track
import queue
import threading
from timeline import Timeline, sponsor_data, public_times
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
const probe = arguments[0], vk=arguments[4];
const vkPage=location.origin==='https://vk.ru' && /^\/(?:music|audios-?\d+)$/.test(location.pathname);
if (vk ? !vkPage : probe ? location.protocol !== 'file:' :
    (location.origin !== 'https://www.youtube.com' || location.pathname !== '/watch')) return null;
const el = vk ? window.orionMusic : document.querySelector(probe ? 'audio' : 'video.html5-main-video');
if (vk && (window.orionPipe?.finished || window.orionPipe?.el.ended)) return {done:true,muted:true};
if (!el || el.readyState < 1) return null;
if (el.mediaKeys) return {error:true};
el.muted = true;
const video = probe ? "" : new URL(location.href).searchParams.get("v");
// geckodriver navigates asynchronously. Ignore the previous document
// until the requested watch page arrives. Never capture a mismatched ID.
if (!probe && !vk && video !== arguments[2]) return null;
if (arguments[3] !== null && !window.orionPipe) {
  // Restore before capture so no audio from the beginning enters the pipe.
  if (!Number.isFinite(el.duration) || el.duration <= arguments[3]) return null;
  if (el.seeking) return null;
  if (Math.abs(el.currentTime-arguments[3])>0.75) {
    el.currentTime=arguments[3];
    return null;
  }
}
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
  el.addEventListener("ended",()=>{
    if(window.orionPipe===pipe){
      pipe.finished=true;
      if(rec.state==="recording")rec.stop();
    }
  },{once:true});
  el.addEventListener("volumechange",()=>{if(!el.muted)el.muted=true});
  pipe.lastPlay = 0;
  pipe.attempts = 0;
  pipe.retryUntil = performance.now()+9000;
}
const p=window.orionPipe;
// Some pages replace the initial source or pause at the first frame.
// Retry the ordinary play action only during startup of accessible media.
if (el.paused && !el.ended && el.readyState >= 2 && performance.now() < p.retryUntil &&
    p.attempts < 4 && (p.attempts===0 || performance.now()-p.lastPlay > 650) &&
    (vk || !document.querySelector("ytd-player-error-message-renderer, .ytp-error, [role=dialog][aria-modal=true]"))) {
  p.lastPlay = performance.now();
  p.attempts++;
  el.play().catch(()=>{if(p.attempts>=4) p.error=true});
}
let chapters = [];
if (!probe && !vk && arguments[1]) {
 const stamp = /\b(?:\d{1,2}:)?\d{1,2}:\d\d\b/;
 for (const root of document.querySelectorAll('ytd-watch-metadata #description-inline-expander, ytd-watch-metadata #description-text, ytd-video-description-transcript-section-renderer + #description')) {
   const text = root.querySelector('#attributed-snippet-text,yt-attributed-string') || root;
   for (const line of (text.textContent||"").split("\n")) {
     if (line.length<240 && stamp.test(line)) chapters.push(line.trim());
   }
 }
 for(const item of document.querySelectorAll('ytd-macro-markers-list-item-renderer, ytd-chapter-renderer')) {
   const title=item.querySelector('#title, h4')?.textContent?.trim();
   const pos=item.querySelector('#time, #time-text, .time')?.textContent?.trim();
   if(title && stamp.test(pos)) chapters.push((pos+' '+title).slice(0,200));
 }
 // Ask the standard chapters panel for its visible labels if the
 // description contains no usable timestamp list.
 if (chapters.length<2 && !p.asked && !document.querySelector('[aria-modal=true]')) {
   const button=document.querySelector('button.ytp-chapter-title, .ytp-chapter-container button');
   if (button && button.textContent.trim()) {p.asked=true;button.click();}
 }
}
const title = vk ? window.orionMusicTitle : document.querySelector('ytd-watch-metadata h1')?.textContent?.trim() ||
              document.title.replace(/ - YouTube$/, "").trim();
const channel = vk ? "" : document.querySelector('ytd-watch-metadata #owner #channel-name a')?.textContent?.trim();
return {title:title.slice(0,160),channel:(channel||"").slice(0,80),video,chapters:chapters.slice(0,160),seconds:el.currentTime,length:el.duration,data:p.queue.splice(0,8),done:p.done,error:p.error,muted:el.muted,
        active:!el.paused && el.readyState>=2 && el.currentTime>0 && p.track.readyState==="live"};
"""


MOVE = r"""
const p=window.orionPipe, t=arguments[0];
if(!p || !p.el || p.el.ended || p.el.mediaKeys || !Number.isFinite(t) || t<0 ||
  t>=p.el.duration || (!arguments[1] && location.origin!==(arguments[2]?'https://vk.ru':'https://www.youtube.com'))) return false;
p.el.muted=true;
p.el.currentTime=t;
p.attempts=0;
p.retryUntil=performance.now()+3500;
p.el.play().catch(()=>{});
return Math.abs(p.el.currentTime-t)<1;
"""


def local_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Firefox:
    def __init__(self, root, probe=False, *, profile=None):
        self.profile = profile if profile is not None else (root / "profile" if root else None)
        self.root, self.probe = root, probe
        self.proc = self.session = None
        self.port = local_port()
        self.timeline=self.signature=None
        self.commands=queue.Queue(maxsize=1)
        self.segments=[]
        self.lines=[]
        self.manual_until=0
        self.autoskips=0
        self.video=""
        self.vk=None
        self.mode = ""
        self.index = self.last_index = self.count = 0
        self.history, self.forward = [], []
        self.pending = None
        self.shuffle = self.repeat = False
        self.resume_at=None
        self.park_until=0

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
                "args":["-headless","-no-remote","-profile",str(self.profile)],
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

    def visit(self, url, resume_at=None):
        if self.probe:
            url = (self.root / "test-player.html").as_uri()
        elif not re.fullmatch(r"https://www\.youtube\.com/watch\?v=[a-zA-Z0-9_-]{11}",url):
            raise ValueError("Invalid media URL")
        if not self.probe:
            self.video=url[-11:]
            self.segments, self.lines = [], []
            self.resume_at=resume_at
            def lookup():
                segments=sponsor_data(url)
                if self.video == url[-11:]:
                    self.segments = segments
            threading.Thread(target=lookup,daemon=True).start()
            def metadata():
                rows=public_times(url)
                if self.video == url[-11:] and len(rows)>len(self.lines):
                    self.lines=rows
            threading.Thread(target=metadata,daemon=True).start()
        self.request("POST",self.session+"/url",{"url":url})

    def open(self, url):
        self.warm()
        self.visit(url)

    def seek(self, text, callback):
        try:
            self.commands.put_nowait((text,callback))
        except queue.Full:
            callback("busy")

    def step(self, direction, automatic=False):
        if self.probe:
            return False
        if self.vk:
            if automatic and self.mode == "track":
                return False
            if direction < 0 and self.history:
                target = self.history[-1]
            elif direction > 0 and self.shuffle and self.count > 1:
                target = (self.index + random.randrange(1, self.count)) % self.count
            else:
                target = self.index + direction
            if not change_track(self, target):
                if not self.repeat or direction < 0 or not change_track(self, 0):
                    return False
            if direction > 0:
                self.history.append(self.last_index)
                self.history = self.history[-100:]
            elif self.history:
                self.history.pop()
            self.last_index = self.index
        else:
            if automatic:
                return False
            if direction < 0:
                if not self.history:
                    return False
                target = self.history.pop()
                self.forward.append(self.video)
            else:
                if self.forward:
                    target = self.forward.pop()
                else:
                    target = invoke(self, r"""
                    if(location.origin!=='https://www.youtube.com')return null;
                    const links=document.querySelectorAll('a.ytp-next-button[href],#related a[href*="/watch?"],ytd-compact-video-renderer a[href*="/watch?"]');
                    for(const a of links){
                      const u=new URL(a.href),v=u.searchParams.get("v");
                      if(u.origin===location.origin && u.pathname==='/watch' && v!==arguments[0] &&
                         /^[a-zA-Z0-9_-]{11}$/.test(v||''))return v;
                    }
                    return null;
                    """, self.video)
                    if not target:
                        return False
                self.history.append(self.video)
                self.history = self.history[-100:]
            invoke(self, """const p=window.orionPipe; if(p){
                p.el.pause(); if(p.rec.state!=='inactive')p.rec.stop(); p.track.stop();
                delete window.orionPipe;
            }""")
            self.visit("https://www.youtube.com/watch?v="+target)
        self.timeline = self.signature = self.resume_at = None
        self.manual_until = 0
        return True

    def transport(self):
        if self.pending is None:
            try:
                self.pending = self.commands.get_nowait()
            except queue.Empty:
                return False
        text, callback = self.pending
        if text in ("@next", "@previous"):
            self.pending = None
            changed = self.step(1 if text == "@next" else -1)
            callback("moved" if changed else "end")
            return changed
        if text in ("@shuffle", "@ordered", "@repeat", "@normal"):
            self.pending = None
            if not self.vk:
                callback("unsupported")
            else:
                if text in ("@shuffle", "@ordered"):
                    self.shuffle = text == "@shuffle"
                else:
                    self.repeat = text == "@repeat"
                callback("moved")
        return False

    def navigate(self, value):
        length=value.get("length")
        current=value.get("seconds")
        if not isinstance(length,(float,int)) or length<=0 or not isinstance(current,(float,int)):
            return
        if value.get("chapters"):
            rows=value["chapters"]
            if len(rows)>=len(self.lines):
                self.lines=rows
        signature=(length,tuple(self.lines),len(self.segments))
        if self.signature != signature:
            self.timeline=Timeline(length,self.lines,self.segments)
            self.signature=signature
        callback=None
        target=current
        try:
            text,callback=self.pending or self.commands.get_nowait()
            self.pending = None
        except queue.Empty:
            if time.monotonic()>=self.manual_until:
                target=self.timeline.after_skips(current)
        else:
            if text.startswith('@') and text not in ('@state','@bookmark'):
                self.pending = (text, callback)
                return
            if text in ("@state","@bookmark"):
                if text=="@bookmark":
                    self.park_until=time.monotonic()+3
                chapter=next((m.title for m in reversed(self.timeline.marks) if m.start<=current),"")
                extra = {"mode": self.mode, "index": self.index} if self.vk else {}
                callback({**extra,"status":"playing" if value.get("active") else "buffering",
                          "video":self.video,"vk":self.vk or "","title":value.get("title","")[:160],
                          "channel":value.get("channel","")[:80],"chapter":chapter[:120],
                          "position":round(current,3),"duration":round(length,3)})
                return
            status,target=self.timeline.choose(text,current)
            if status!="moved":
                callback(status)
                return
            self.manual_until=time.monotonic()+5
        if not callback and target<=current+.04:
            return
        # Seek the current media element only. The encoder, SSH session,
        # playback queue, stream ID and the user's account stay in place.
        success=self.request("POST",self.session+"/execute/sync",{"script":MOVE,"args":[target,self.probe,bool(self.vk)]})
        if callback:callback("moved" if success else "failed")
        elif success:self.autoskips+=1

    def packets(self, stop):
        previous_position=None
        poll_at=0
        deadline = time.monotonic() + 22
        while not stop.is_set() and time.monotonic() < deadline:
            if self.transport():
                yield None  # The next MediaRecorder starts a fresh Ogg stream.
                previous_position = None
                poll_at = 0
                deadline = time.monotonic() + 16
                continue
            poll=time.monotonic()>=poll_at
            value = self.request("POST",self.session+"/execute/sync",{"script":PULL,"args":[self.probe,poll,self.video,self.resume_at,bool(self.vk)]})
            if value:
                if value.get("error") or not value.get("muted"):
                    raise RuntimeError("No accessible muted player")
                if poll:
                    poll_at=time.monotonic()+(15 if len(self.lines)>1 else 1.4)
                if self.resume_at is not None:
                    self.resume_at=None
                    self.manual_until=time.monotonic()+3
                self.navigate(value)
                # A recaptured track can report muted even with real packets.
                # Require the muted tab's playback clock to keep advancing.
                if value.get("active") and value.get("seconds") != previous_position:
                    deadline = time.monotonic() + 15
                    previous_position=value.get("seconds")
                for packet in value.get("data", []):
                    yield base64.b64decode(packet, validate=True)
                if value.get("done"):
                    if not self.step(1, automatic=True):
                        return
                    yield None
                    previous_position = None
                    poll_at = 0
                    deadline = time.monotonic() + 16
            stop.wait(.09)
        if not stop.is_set():
            raise RuntimeError("No playback from browser")

    def suspend(self):
        # Tear down capture before retaining a muted, paused tab. A new
        # encoder on resume must receive a fresh Ogg header.
        script = """
        const p=window.orionPipe;
        if(!p || !p.el || p.el.ended || p.el.mediaKeys ||
           (arguments[2]?location.origin!=='https://vk.ru':(location.origin!=='https://www.youtube.com' ||
           new URL(location.href).searchParams.get("v")!==arguments[0]))) return false;
        p.el.muted=true;
        p.el.pause();
        if(p.rec.state!=="inactive") p.rec.stop();
        p.track.stop();
        delete window.orionPipe;
        return p.el.paused && p.el.muted;
        """
        self.park_until=0
        return self.request("POST",self.session+"/execute/sync",{"script":script,"args":[self.video,None,bool(self.vk)]})

    def restore(self, position):
        script = """
        const el=arguments[2]?window.orionMusic:document.querySelector("video.html5-main-video");
        if(!el || !el.muted || !el.paused || el.ended || el.mediaKeys ||
           (arguments[2]?location.origin!=='https://vk.ru':(location.origin!=='https://www.youtube.com' ||
           new URL(location.href).searchParams.get("v")!==arguments[0])) ||
           !Number.isFinite(el.duration) || arguments[1]>=el.duration) return false;
        el.currentTime=arguments[1];
        return true;
        """
        if not self.request("POST",self.session+"/execute/sync",{"script":script,"args":[self.video,position,bool(self.vk)]}):
            return False
        self.commands=queue.Queue(maxsize=1)
        self.pending=None
        self.resume_at=position
        return True

    def close(self):
        if self.session:
            with contextlib.suppress(Exception):
                self.request("DELETE",self.session,timeout=5)
            self.session = None
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            self.proc.wait(timeout=3)
        self.proc = None
