"""Pack only public sources and a completed ARM64 Bridge with its PCM payload."""
from pathlib import Path
import gzip, io, re, sys, tarfile

here = Path(__file__).resolve().parent
repo = here.parents[1]
device = repo/"packaging/speaker"
orion = repo/"scripts/orion"
binary = Path(sys.argv[1]).read_bytes()
version = sys.argv[2]
assert binary[:6] == b"\x7fELF\x02\x01" and binary[18:20] == b"\xb7\x00"
assert re.fullmatch(r"[a-z0-9.-]{1,60}",version) and version.encode() in binary
with (here/"speaker.pack").open("wb") as file, gzip.GzipFile(filename="", mode="wb", fileobj=file, mtime=0) as compressed, tarfile.open(fileobj=compressed,mode="w|") as archive:
    def put(name,data,exe=False):
        entry = tarfile.TarInfo(name)
        entry.mode = 0o755 if exe else 0o644
        entry.size = len(data)
        archive.addfile(entry,io.BytesIO(data))
    def add(name,path,exe=False):
        put(name,path.read_bytes().replace(b"\r\n",b"\n"),exe)
    put("bridge/bin/quasar-bridge", binary, True)
    put("bridge/ARCH",b"arm64\n")
    put("bridge/VERSION",(version+"\n").encode())
    for name in ("LICENSE","NOTICE","THIRD_PARTY_NOTICES","SOURCE.md"):
        add("bridge/"+name,repo/name)
    add("bridge/docs/README.md",repo/"README.md")
    for name in ("start.sh","control.sh","install.sh","setup.sh","uninstall.sh","S96quasar-bridge","firmware.sh","config.device.example.json"):
        add("bridge/"+name,device/name,True)
    for name in ("public_audio.py","timeline.py"):
        add("audio/py/"+name,orion/name)
    add("profile.sh",orion/"gpt-profile.sh",True)
    for name in ("install-orion.sh","activate.sh"):
        add(name,here/name,True)
    put("audio/py/js/qjs",b'#!/bin/sh\nset -eu\nd=/data/orion-audio-v1/py\nexec "$d/ld" --library-path "$d/lib" "$d/js/qjs.bin" "$@"\n',True)
