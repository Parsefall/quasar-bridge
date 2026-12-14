"""Read the displayed home cards and bell in the dedicated player profile.
No cookies, storage, private endpoints, comments or watch-history requests.
"""
import contextlib
import re
import time
from firefox_player import Firefox

HOME = "https://www.youtube.com/"

HOME_PAGE = r"""
if(location.origin!=="https://www.youtube.com"||location.pathname!=="/")return null;
const bell=document.querySelector("ytd-notification-topbar-button-renderer button");
if(!bell||!document.querySelector("#avatar-btn"))return null;
const result=[],seen=new Set();
for(const el of document.querySelectorAll("ytd-rich-item-renderer")){
 if (!el.getClientRects().length || el.querySelector("ytd-ad-slot-renderer,ad-badge-view-model,feed-ad-metadata-view-model,ytd-display-ad-renderer,ytd-promoted-sparkles-web-renderer,ytd-in-feed-ad-layout-renderer,ytd-promoted-video-renderer,yt-ad-slot-view-model,.ytd-promoted-video-renderer,yt-inline-playback-ad-renderer")) continue;
 if([...el.querySelectorAll('badge-shape,yt-badge-shape,.yt-badge-shape__text,.ytContentMetadataViewModelMetadataText')].some(e=>/^(?:реклама|спонсорский материал|sponsored|ad|advertisement)(?:$|\s*·)/i.test(e.innerText?.trim()||"")))continue;
 const a=el.querySelector('a.ytLockupMetadataViewModelTitle[href^="/watch?"],a#video-title-link[href^="/watch?"],a#video-title[href^="/watch?"]');
 if(!a)continue;
 const url=new URL(a.href);
 const video=url.searchParams.get("v");
 if(url.origin!==location.origin || url.pathname!=="/watch" || !/^[A-Za-z0-9_-]{11}$/.test(video||"") || seen.has(video))continue;
 const title=a.innerText?.trim(), channel=el.querySelector('a[href^="/@"],a[href^="/channel/"],ytd-channel-name a')?.innerText?.trim();
 if(!title||!channel)continue;
 const width=el.querySelector('.ytThumbnailOverlayProgressBarHostWatchedProgressBarSegment,ytd-thumbnail-overlay-resume-playback-renderer #progress')?.style.width;
 const progress=/^\d+(?:\.\d+)?%$/.test(width||"") ? Math.round(parseFloat(width)): -1;
 const time=[...el.querySelectorAll('.ytContentMetadataViewModelMetadataText,.yt-content-metadata-view-model__metadata-text,#metadata-line span')].map(e=>e.innerText?.trim()).find(t=>/назад|ago\b|вчера|сегодня/i.test(t||""))||"";
 seen.add(video);
 result.push({video,title,channel,age:time,progress,kind:"home"});
 if(result.length>=30)break;
}
return result;
"""
BELL_OPEN = r"""
if(location.origin!=="https://www.youtube.com"||location.pathname!=="/")return false;
const b=document.querySelector('ytd-notification-topbar-button-renderer button');
if(!b)return false;
if(!document.querySelector('ytd-notification-renderer')?.getClientRects().length)b.click();
return true;
"""
BELL_PAGE = r"""
if(location.origin!=="https://www.youtube.com"||location.pathname!=="/")return null;
const rows=[...document.querySelectorAll('ytd-notification-renderer')].filter(e=>e.getClientRects().length);
if(!rows.length)return document.querySelector('ytd-multi-page-menu-renderer ytd-background-promo-renderer')?[]:null;
const result=[];
for(const el of rows){
 const a=el.querySelector('a[href^="/watch?"],a[href^="https://www.youtube.com/watch?"]');
 if(!a)continue;
 const u=new URL(a.href);
 if(u.origin!==location.origin || u.pathname!=="/watch" || u.searchParams.has("lc"))continue;
 const video=u.searchParams.get("v");
 if(!/^[A-Za-z0-9_-]{11}$/.test(video||""))continue;
 const m=el.querySelector(".message,#message"), msg=m?.innerText?.trim()||"";
 const pieces=[...m?.querySelectorAll('span')||[]].map(s=>s.innerText.trim()).filter(Boolean);
 const age=el.querySelector('.metadata,#metadata')?.innerText?.trim()||"";
 if(msg)result.push({video,msg,pieces,age});
 if(result.length>=30)break;
}
return result;
"""

def clean(s, length=140):
    return " ".join((s or "").split())[:length]


def notice(row):
    """Only parse actual video announcements. Never pass comment text."""
    msg=clean(row["msg"],500)
    parts=[clean(p) for p in row["pieces"] if clean(p)]
    kind="upload"
    channel=title=""
    if re.match(r"^Новое видео на канале\b",msg,re.I):
        if len(parts)>=4 and parts[2].strip(' «»"') in (":","—","–"):
            channel,title=parts[1]," ".join(parts[3:])
        else:
            m=re.match(r"^Новое видео на канале\s+(.+?)\s*:\s*(.+)",msg,re.I)
            if m:
                channel,title=m.groups()
    else:
        m=re.match(r"^(.+?)\s+(?:uploaded|загрузил[аи]? видео|опубликовал[аи]? видео|добавил[аи]? видео)\s*:\s*(.+)$",msg,re.I)
        if m:
            channel,title=m.groups()
        else:
            m=re.match(r"^(?:рекомендуем(?: вам)?|recommended(?: for you)?)\s*:\s*(.+)",msg,re.I)
            if m:
                kind,title="suggestion",m[1]
    if not title or not channel and kind=="upload":
        return None
    return dict(video=row["video"],title=clean(title.strip(' «»"')),channel=clean(channel.strip(' «»"'),80),
                age=clean(row["age"],48),progress=-1,kind=kind)


def collect(browser, scope):
    if scope not in ("all","home","bell"):
        raise ValueError("Invalid feed type")
    def js(code):
        return browser.request("POST",browser.session+"/execute/sync",{"script":code,"args":[]})
    browser.request("POST",browser.session+"/url",{"url":HOME})
    home=None
    for _ in range(32):
        time.sleep(.28)
        home=js(HOME_PAGE)
        if home and len(home)>=4:
            break
    if home is None:
        return {"error":"login"}
    if not home and scope=="home":
        return {"error":"empty"}
    result={"home":home,"bell":[],"bell_ok":False}
    if scope!="home" and js(BELL_OPEN):
        for _ in range(16):
            time.sleep(.25)
            rows=js(BELL_PAGE)
            if rows is not None:
                result["bell"]=[item for row in rows if (item:=notice(row))]
                result["bell_ok"]=True
                break
    return result


def read_feed(root, profile, scope):
    # A busy VK tab or interactive login must not be closed or taken over.
    if not profile.is_dir():
        return {"error":"login"}
    browser=Firefox(root, profile=profile)
    try:
        browser.warm()
        return collect(browser,scope)
    except Exception:
        return {"error":"busy"}
    finally:
        with contextlib.suppress(Exception):
            browser.close()
