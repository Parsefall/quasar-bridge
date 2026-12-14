"""Station-scoped YouTube pairing. Google sign-in happens in Firefox.
A local panel starts a separate background reader over verified SSH.
"""
import argparse
import contextlib
import hashlib
import json
import os
from pathlib import Path
import queue
import re
import secrets
import shutil
import subprocess
import sys
import threading
import time

from youtube_feed import read_feed

BRIDGE = "/data/opt/quasar-bridge/app/bin/quasar-bridge"
ADDONS = {"uBlock0@raymondhill.net", "sponsorBlocker@ajay.app"}
FLAGS = getattr(subprocess, "CREATE_NO_WINDOW", 0)


def folder(args):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]{0,180}", args.host) or not 1 <= args.port <= 65535:
        raise ValueError("Invalid host")
    key = hashlib.sha256(f"{args.host.lower()}:{args.port}".encode()).hexdigest()[:20]
    path = args.player / "youtube-users" / key
    path.mkdir(parents=True, exist_ok=True)
    return path


def profile(args):
    base = folder(args)
    name = (base / "selected").read_text(encoding="ascii").strip()
    if name == "existing":
        return args.player / "profile"
    if not re.fullmatch("[a-f0-9]{32}",name):
        raise ValueError("Invalid profile choice")
    return base / name


def extensions_ok(path):
    try:
        data=json.loads((path / "extensions.json").read_text(encoding="utf-8"))
        return ADDONS.issubset({a["id"] for a in data["addons"] if a.get("active")})
    except (OSError,ValueError,TypeError,KeyError):
        return False


def new_profile(args):
    base=folder(args)
    name=secrets.token_hex(16)
    path=base/name
    (path/"extensions").mkdir(parents=True)
    for addon in ADDONS:
        src=args.player/"profile"/"extensions"/(addon+".xpi")
        shutil.copyfile(src,path/"extensions"/src.name)
    prefs={
        "extensions.autoDisableScopes":0, "dom.webnotifications.enabled":False,
        "dom.push.enabled":False,"media.volume_scale":"0.0",
        "media.autoplay.default":1,"browser.shell.checkDefaultBrowser":False,
        "permissions.default.microphone":2,"permissions.default.camera":2,
        "browser.sessionstore.resume_from_crash":False}
    (path/"user.js").write_text("".join(f'user_pref("{k}",{json.dumps(v)});\n' for k,v in prefs.items()),encoding="utf-8")
    (base/"selected").write_text(name,encoding="ascii")
    return path


def command(a):
    return [a.ssh,"-T","-p",str(a.port),"-i",str(a.key),
            "-o","BatchMode=yes","-o","StrictHostKeyChecking=yes",
            "-o","IdentitiesOnly=yes","-o","ClearAllForwardings=yes",
            "-o","ServerAliveInterval=18","-o","ServerAliveCountMax=3",
            "-o","ConnectTimeout=8","root@"+a.host,BRIDGE+" -youtube-account"]


def read_status(base):
    try:
        stamp=(base/"status").stat().st_mtime
        if not -3 < time.time()-stamp < 14:
            return "offline"
        return (base/"status").read_text(encoding="ascii").strip()
    except OSError:
        return "offline"


def status(base,value):
    temp=base/f"status-{os.getpid()}.tmp"
    with contextlib.suppress(OSError):
        temp.write_text(value,encoding="ascii")
        os.replace(temp,base/"status")


LOGIN_URL="https://accounts.google.com/AccountChooser?service=youtube&continue=https%3A%2F%2Fwww.youtube.com%2F"


def open_login(player,path):
    env={k:v for k,v in os.environ.items() if k not in ("SSH_AGENT_PID","SSH_AUTH_SOCK")}
    return subprocess.Popen([str(player/"core/firefox.exe"),"-no-remote","-profile",str(path),
                             LOGIN_URL],env=env,creationflags=FLAGS)


def handle_request(player,path,req,window):
    scope=req.get("scope")
    if window is not None and window.poll() is None:
        return {"error":"busy"},window
    if not extensions_ok(path):
        return {"error":"busy"},None
    if scope=="sign_in":
        # No caller-supplied address or profile. Ignore delayed requests.
        until=req.get("until")
        if set(req)!={"id","scope","until"} or type(until) is not int or not 0<=until-time.time()<=15:
            return {"error":"busy"},None
        try:
            window=open_login(player,path)
            try:
                window.wait(timeout=.7)
                return {"error":"busy"},None
            except subprocess.TimeoutExpired:
                return {"opened":True},window
        except OSError:
            return {"error":"busy"},None
    if set(req)!={"id","scope"} or scope not in ("home","bell","all"):
        return {"error":"busy"},None
    return read_feed(player,path,scope),None


def run(a):
    base=folder(a)
    path=profile(a)
    if not extensions_ok(path):
        status(base,"extensions")
        return 2
    proc=subprocess.Popen(command(a),stdin=subprocess.PIPE,stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL,creationflags=FLAGS)
    inbox=queue.Queue(maxsize=3)
    def reader():
        try:
            while line:=proc.stdout.readline(1024):
                inbox.put(line.strip(),timeout=3)
        finally:
            with contextlib.suppress(queue.Full):
                inbox.put(None,timeout=1)
    threading.Thread(target=reader,daemon=True).start()
    state="starting"
    window=None
    def send(data):
        proc.stdin.write(data+b"\n")
        proc.stdin.flush()
    try:
        if inbox.get(timeout=15)!=b"ready":
            return 3
        state="online"
        status(base,state)
        while proc.poll() is None:
            if window is not None and window.poll() is not None:
                window=None
                state="online"
            if (base/"unlink").exists():
                send(b"unlink")
                proc.wait(timeout=22)
                (base/"unlink").unlink(missing_ok=True)
                return 0
            status(base,state)
            try:
                line=inbox.get(timeout=2)
            except queue.Empty:
                continue
            if line is None:
                break
            req=json.loads(line)
            if not isinstance(req,dict) or not re.fullmatch(r"[A-Z2-7]{26}",req.get("id","")):
                break
            status(base,"reading")
            data,window=handle_request(a.player,path,req,window)
            state="window" if window is not None else data.get("error","online")
            if (base/"unlink").exists():
                continue
            result=json.dumps({"id":req["id"],"feed":data},ensure_ascii=False,separators=(",",":")).encode()
            if len(result)>55000:
                result=json.dumps({"id":req["id"],"feed":{"error":"busy"}}).encode()
            send(result)
    except (queue.Empty,ValueError,KeyError,OSError,subprocess.TimeoutExpired):
        return 4
    finally:
        if state!="starting":
            status(base,"offline")
        with contextlib.suppress(OSError):
            proc.stdin.close()
        if proc.poll() is None:
            with contextlib.suppress(subprocess.TimeoutExpired):
                proc.wait(timeout=3)
            if proc.poll() is None:
                proc.terminate()
    return 0


def start(a):
    base=folder(a)
    if read_status(base) not in ("offline","extensions"):
        return
    (base/"unlink").unlink(missing_ok=True)
    flags=FLAGS
    py=Path(sys.executable)
    if os.name=="nt" and py.with_name("pythonw.exe").is_file():
        py=py.with_name("pythonw.exe")
    status(base,"starting")
    subprocess.Popen([str(py),str(Path(__file__).resolve()),"--run","--player",str(a.player),
                      "--host",a.host,"--port",str(a.port),"--ssh",a.ssh,"--key",str(a.key)],
                     stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,
                     creationflags=flags)


def panel(a):
    import tkinter as tk
    from tkinter import messagebox
    base=folder(a)
    win=tk.Tk()
    win.title("YouTube на Станции")
    win.resizable(False,False)
    win.configure(bg="#10151c",padx=28,pady=24)
    def line(text,fg="#dde4ee",size=11,bold=False,pady=6):
        label=tk.Label(win,text=text,bg="#10151c",fg=fg,font=("Segoe UI",size,"bold" if bold else "normal"),
                       justify="left",wraplength=550,anchor="w")
        label.pack(fill="x",pady=pady)
        return label
    line("ORION     /     "+a.host,"#86cfb7",10,True)
    line("YouTube на Станции",size=21,bold=True,pady=0)
    current=line("Проверяю подключение…","#99d3ff")
    line("Войди на сайте YouTube. Затем закрой окно Firefox и подключи сводку. Пароль остаётся в браузере.")
    line("По запросу Станция получит карточки роликов и отметки просмотра. Когда открывается колокольчик, его счётчик может сброситься. Названия получит GPT, их услышат люди рядом. После голосового подтверждения на ПК может открыться окно входа.","#afbccc",10)
    login=None
    def open_browser(fresh):
        nonlocal login
        try:
            if read_status(base) not in ("offline","extensions") or login and login.poll() is None:
                raise ValueError()
            path=new_profile(a) if fresh or not (base/"selected").exists() else profile(a)
            login=open_login(a.player,path)
        except (OSError,ValueError):
            messagebox.showwarning("Вход","Сначала отключи сводку и закрой отдельный Firefox. Проверь наличие двух расширений.")
    def enable():
        if login and login.poll() is None:
            messagebox.showinfo("Вход","Заверши вход и закрой окно Firefox.")
            return
        try:
            if not extensions_ok(profile(a)):
                raise ValueError()
            start(a)
        except (ValueError,OSError):
            messagebox.showinfo("Подключение","Сначала войди в YouTube и проверь uBlock Origin и SponsorBlock в Firefox.")
    def unlink():
        (base/"unlink").touch()
    def button(text,action,primary=False):
        tk.Button(win,text=text,command=action,bg="#96e2bf" if primary else "#223042",
                  fg="#10151c" if primary else "#eff5ff",relief="flat",cursor="hand2",font=("Segoe UI",11,"bold"),
                  padx=15,pady=9).pack(fill="x",pady=4)
    button("Войти в YouTube",lambda:open_browser(False))
    button("Подключить сводку",enable,True)
    button("Отключить сводку",unlink)
    button("Отдельный профиль для другого человека",lambda:open_browser(True))
    line("Для смены владельца отключи сводку до создания профиля. Отключение не удаляет данные Firefox на этом ПК. Для свежих данных оставь ПК включённым.","#afbccc",10)
    msgs={"window":"Вход на компьютере  •  закрой Firefox после входа","starting":"Подключаюсь…","online":"Подключено  •  ожидание запроса","offline":"Нет связи  •  проверь SSH и запусти подключение",
          "reading":"Обновляю карточки…","busy":"Браузер занят. Повтори позже.","extensions":"Проверь расширения Firefox","login":"Нужен повторный вход","empty":"Главная пока пуста"}
    def tick():
        current.configure(text=msgs.get(read_status(base),"Нет связи"))
        win.after(1100,tick)
    tick()
    win.mainloop()


if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--player",type=Path,required=True)
    p.add_argument("--host",required=True)
    p.add_argument("--port",default=2222,type=int)
    p.add_argument("--key",required=True,type=Path)
    p.add_argument("--ssh",default="ssh")
    p.add_argument("--run",action="store_true")
    p.add_argument("--connect",action="store_true")
    p.add_argument("--existing",action="store_true",help="explicitly link this station to the existing dedicated player account")
    a=p.parse_args()
    a.player=a.player.resolve()
    a.key=a.key.resolve()
    base=folder(a)
    if a.run:
        sys.exit(run(a))
    if a.existing and not (base/"selected").exists():
        (base/"selected").write_text("existing",encoding="ascii")
    if a.connect:
        start(a)
    else:
        panel(a)
