"""Playback navigation. All offsets are seconds on the original video."""
from dataclasses import dataclass
import hashlib
import json
import math
import re
import os
import subprocess
import sys
import urllib.parse
import urllib.request

CATEGORIES = ("sponsor", "selfpromo", "interaction", "intro", "outro",
              "preview", "filler", "music_offtopic", "chapter", "poi_highlight")
PERFORMANCE = re.compile(r"\b(?:раунд\w*|round\w*|куплет\w*|verse\w*|припев\w*|chorus|трек|песн[яи]|music|song|performance|бит|фристайл|freestyle)\b",re.I)
# Accept explicit ad break headings only. A title discussing ads,
# a song called "Реклама" or an unbounded last chapter is ambiguous.
AD_BREAK = re.compile(
    r"^(?:реклама|рекламн(?:ая (?:пауза|интеграция|вставка)|ый блок)|"
    r"наш спонсор|спонсор выпуска|партнер выпуска|ad break|sponsor(?:ed segment)?|"
    r"paid promotion|advertisement)(?:$|\s*[:–—-]\s*\S)",re.I)
STAMP = re.compile(r"(?<![\d:])(?:(\d{1,2}):)?([0-5]?\d):([0-5]\d)(?:\s*(AM|PM)\b)?",re.I)
NUMBERS = {
    "ноль":0, "одну":1, "один":1, "одна":1, "две":2, "два":2, "три":3,
    "четыре":4, "пять":5, "шесть":6, "семь":7, "восемь":8, "девять":9,
    "десять":10, "одиннадцать":11, "двенадцать":12, "тринадцать":13,
    "четырнадцать":14, "пятнадцать":15, "шестнадцать":16, "семнадцать":17,
    "восемнадцать":18, "девятнадцать":19, "двадцать":20, "тридцать":30,
    "сорок":40, "пятьдесят":50, "шестьдесят":60, "семьдесят":70,
    "восемьдесят":80, "девяносто":90, "сто":100,
}
ORDINALS = ("перв","втор","трет","четверт","пят","шест","седьм","восьм","девят","десят")
KINDS = {"round":r"раунд|round", "verse":r"куплет|verse", "chorus":r"припев|chorus",
         "judge":r"судейств|судь[ия]|judg|оценк|результат", "interview":r"интервью|interview",
         "music":r"музык|песн|трек|music|song", "battle":r"бат[лт]|battle",
         "chapter":r"глав|эпизод|выступлени|участник|chapter"}


@dataclass(frozen=True,order=True)
class Mark:
    start: float
    title: str


@dataclass(frozen=True, order=True)
class Segment:
    start: float
    end: float
    category: str


def norm(s):
    return " ".join(s.casefold().replace("ё","е").split())


def digits(s):
    def number(m):
        word=m[0]
        if word in NUMBERS:
            return str(NUMBERS[word])
        for i,prefix in enumerate(ORDINALS,1):
            if word.startswith(prefix) and word[len(prefix):] in ("ый","ого","ому","ая","ую","ой","ом","я","ю","ий","его","ем","ей","ему","е","ое"):
                return str(i)
        return word
    out=re.sub(r"[а-я]+",number,norm(s))
    return re.sub(r"\b([2-9]0) ([1-9])(?= (?:сек|мин|час))",lambda m:str(int(m[1])+int(m[2])),out)


def timestamp(m):
    h,mm,ss,am=m.groups()
    mm=int(mm)
    # A translated YouTube description sometimes displays 14:05 as 2:05 PM.
    if am and not h:
        mm=mm%12+(12 if am.upper()=="PM" else 0)
    return int(h or 0)*3600+mm*60+int(ss)


def extract_marks(lines,duration):
    marks={}
    for line in lines[:160]:
        if not isinstance(line,str) or len(line)>240:
            continue
        m=STAMP.search(line)
        if not m or STAMP.search(line,m.end()):
            continue
        start=timestamp(m)
        title=(line[:m.start()]+" "+line[m.end():]).strip(" \t|—–-:[]()•")
        if title and start < duration and "http" not in title.lower():
            marks.setdefault(start,Mark(start,title[:120]))
    return sorted(marks.values())


def public_times(url):
    # The collapsed web description can omit all the chapter links.
    # Ask for public metadata only, without cookies or a browser profile.
    if not re.fullmatch(r"https://www\.youtube\.com/watch\?v=[a-zA-Z0-9_-]{11}",url):
        return []
    try:
        p=subprocess.run([sys.executable,"-m","yt_dlp","--ignore-config","--no-plugin-dirs",
            "--no-cache-dir","--no-playlist","--simulate","--ignore-no-formats-error",
            "--socket-timeout","4","--extractor-retries","0","--retries","0",
            "--print","%(description)j","--print","%(chapters)j","--",url],
            env={**os.environ,"PYTHONIOENCODING":"utf-8"},encoding="utf-8",timeout=10,
            stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,stdin=subprocess.DEVNULL,
            creationflags=getattr(subprocess,"CREATE_NO_WINDOW",0))
        data=p.stdout.splitlines()
        description=json.loads(data[0]) if data and data[0]!="NA" else ""
        rows=[s for s in (description or "").splitlines() if STAMP.search(s) and len(s)<=240]
        if len(data)>1 and data[1]!="NA":
            for item in json.loads(data[1]) or []:
                t=int(item["start_time"])
                rows.append(f'{t//3600}:{t//60%60:02d}:{t%60:02d} {item["title"]}')
        return rows[:160]
    except (ValueError,TypeError,KeyError,OSError,subprocess.SubprocessError):
        return []


def sponsor_data(url):
    # Request a four-character hash bucket. Only this process compares IDs.
    video=urllib.parse.parse_qs(urllib.parse.urlsplit(url).query).get("v",[""])[0]
    if not re.fullmatch(r"[a-zA-Z0-9_-]{11}",video):
        return []
    prefix=hashlib.sha256(video.encode()).hexdigest()[:4]
    query=urllib.parse.urlencode(dict(categories=json.dumps(CATEGORIES,separators=(",",":")),
                                     actionTypes='["skip","mute","chapter","poi"]'))
    try:
        with urllib.request.urlopen("https://sponsor.ajay.app/api/skipSegments/"+prefix+"?"+query,timeout=4) as res:
            groups=json.loads(res.read(2_000_001))
        items=next((g["segments"][:200] for g in groups if g.get("videoID")==video),[])
        return audio_actions(items)
    except (OSError,ValueError,TypeError,KeyError,AttributeError):
        return []


def audio_actions(items):
    # This player has no video. A marked spoken promotion would otherwise
    # leave only silence, so treat audio-only promo mutes as skips.
    return [{**s,"actionType":"skip"} if s.get("actionType")=="mute" and
            s.get("category") in ("sponsor","selfpromo","interaction") else s
            for s in items if isinstance(s,dict)]


def segment_map(items,duration):
    marks,skip,points=[],[],[]
    for item in items:
        try:
            a,b=map(float,item["segment"])
            cat=item["category"]
            action=item["actionType"]
            length=float(item.get("videoDuration") or 0)
            if not 0<=a<duration or length and abs(length-duration)>max(4,duration*.015):
                continue
            if cat=="chapter" and action=="chapter":
                marks.append(Mark(a,str(item.get("description",""))[:120]))
            elif cat=="poi_highlight" and action=="poi":
                points.append(a)
            elif cat in CATEGORIES[:-2] and action=="skip" and a<b<=duration+1 and b-a<duration*.85:
                skip.append(Segment(a,min(duration,b),cat))
        except (ValueError,KeyError,TypeError,OverflowError):
            continue
    return sorted(marks),sorted(skip),sorted(points)


def kind(s,key):
    return bool(re.search(r"\b(?:"+KINDS[key]+r")",s,re.I))


def number(label):
    label=digits(label)
    found=re.search(r"\b(?:раунд\w*|round|куплет\w*|verse|припев\w*|chorus|глава|chapter)\s*[№#.: -]*(\d+|iii|ii|iv|i|v)\b",label)
    if not found:
        found=re.search(r"\b(\d+|iii|ii|iv|i|v)(?:-?[йя]|-?ый)?\s*(?:раунд|round|куплет|verse|припев|chorus|глав)",label)
    if found:
        val=found[1]
        return int(val) if val.isdigit() else {"i":1,"ii":2,"iii":3,"iv":4,"v":5}[val]
    return None


class Timeline:
    def __init__(self,length,lines=(),items=()):
        self.length=float(length)
        if not math.isfinite(self.length) or self.length<=0:
            raise ValueError("invalid video length")
        extra,self.segments,self.highlights=segment_map(items,self.length)
        self.marks=extract_marks(lines,self.length)
        for mark in extra:
            if mark.title and all(abs(m.start-mark.start)>3 for m in self.marks):
                self.marks.append(mark)
        self.marks.sort()
        self.battle=any(kind(m.title,"round") for m in self.marks)
        self.skip=[]
        for seg in self.segments:
            if seg.category=="music_offtopic" and self.battle:
                continue
            # Never discard a performance because its category is marked
            # as a tangent, an intro or a non-musical passage.
            if seg.category not in ("sponsor","selfpromo","interaction"):
                if any(PERFORMANCE.search(m.title) and m.start < seg.end and
                       (self.marks[i+1].start if i+1<len(self.marks) else self.length)>seg.start
                       for i,m in enumerate(self.marks)):
                    continue
            self.skip.append(seg)
        for cur,nxt in zip(self.marks,self.marks[1:]):
            title=norm(cur.title).strip("[]() ")
            gap=nxt.start-cur.start
            if (AD_BREAK.match(title) and not PERFORMANCE.search(title)
                    and 1<=gap<=240 and gap<self.length*.5):
                self.skip.append(Segment(cur.start,nxt.start,"sponsor"))
        if len(self.marks)>=2:
            intro,first=self.marks[:2]
            if (intro.start<2 and re.search(r"\b(?:intro|интро|вступлени\w*|заставка|предисловие)\b",norm(intro.title))
                    and PERFORMANCE.search(first.title) and first.start<self.length*.7):
                self.skip.append(Segment(0,first.start,"intro"))
        self.skip.sort()

    def after_skips(self,at):
        for seg in self.skip:
            if seg.start<=at<seg.end-.04:
                at=seg.end
        return at

    def choose(self,raw,at):
        s=digits(raw)
        if not math.isfinite(at) or at<0:
            return "invalid",None
        jump=lambda t: ("moved",t) if 0<=t<self.length else ("range",None)
        direction=-1 if re.search(r"назад|отмотай|предыдущ",s) else 1
        absolute=STAMP.search(s)
        if absolute:
            seconds=timestamp(absolute)
            return jump(at+direction*seconds if re.search("назад|вперед",s) else seconds)
        s=re.sub(r"(?<!\d )\b(?:на |к )?(минуту|секунду|час)\b",lambda m: "1 "+m[1],s)
        units=re.findall(r"\b(\d+)\s*(час\w*|минут\w*|секунд\w*|мин|сек|с)\b",s)
        if units or "полминут" in s:
            value=sum(int(n)*(3600 if unit.startswith("час") else 60 if unit.startswith("мин") else 1) for n,unit in units)
            if "полминут" in s:value+=30
            exact=bool(re.search(r"на отметк|к отметк|на таймкод|с отметк|с начала видео",s))
            if re.search(r"на (?:перв|втор|трет|четв[её]рт|пят|шест|седьм|восьм|девят|десят)\w* (?:минуту|секунду)",norm(raw)):
                exact=True
            if "назад" in s or "вперед" in s:exact=False
            return jump(value if exact else max(0,at+direction*value))
        if "полторы минуты" in s:
            return jump(max(0,at+direction*90))
        if "самое интересное" in s or "хайлайт" in s:
            return jump(self.highlights[0]) if self.highlights else ("missing",None)
        if "интро" in s or "вступлени" in s or "заставк" in s:
            dest=self.after_skips(0)
            if dest>at:return jump(dest)
            return ("missing",None)
        key=next((k for k in KINDS if kind(s,k)),None)
        if key is None:
            if re.search("начал|заново",s):return jump(0)
            return "invalid",None
        entries=self.marks
        if key=="battle": key="round"
        if key=="chapter":
            if "выступлени" in s or "участник" in s:
                entries=[m for m in entries if kind(m.title,"round")]
        else:
            entries=[m for m in entries if kind(m.title,key)]
        if key=="music" and not entries:
            entries=[m for m in self.marks if kind(m.title,"verse") or kind(m.title,"round")]
            if not entries:
                initial=self.after_skips(0)
                if initial>0: return jump(initial)
        if not entries:return "missing",None
        target=number(s)
        if target is None:
            n=re.search(r"\b(\d+)\b",s)
            target=int(n[1]) if n else None
        if target is not None:
            if not 1<=target<=200:return "range",None
            if key!="chapter" and any(number(m.title) for m in entries):
                options=[m for m in entries if number(m.title)==target]
                return jump(options[0].start) if options else ("missing",None)
            return jump(entries[target-1].start) if target<=len(entries) else ("missing",None)
        if key=="round" and ("следующ" in s or "предыдущ" in s or "пропусти" in s):
            seen=set()
            distinct=[]
            for mark in entries:
                n=number(mark.title)
                if n is None or n not in seen:distinct.append(mark)
                seen.add(n)
            entries=distinct
        if "следующ" in s or "пропусти" in s:
            found=next((m for m in entries if m.start>at+1),None)
            return jump(found.start) if found else ("end",None)
        if "предыдущ" in s:
            previous=[m for m in entries if m.start<=at+0.35]
            return jump(previous[-2].start) if len(previous)>1 else ("missing",None)
        if key in ("music","judge","interview") or "баттл" in s:
            return jump(entries[0].start)
        current=next((m for m in reversed(entries) if m.start<=at+.35),entries[0])
        return jump(current.start)
