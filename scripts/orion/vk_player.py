"""Search only VK Music's visible results in the dedicated muted tab."""
import hashlib
import time

# The site plays an off-document HTMLAudioElement. Retain the element
# for a single user-selected track, without accessing URLs or session data.
SELECT = r"""
if (!["vk.ru","vk.com"].includes(location.hostname) || location.pathname!=="/music") return null;
const field=document.querySelector('#audio_search');
if(!field || field.value!==arguments[0]) return null;
const rows=Array.from(document.querySelectorAll('.audio_row')).filter(r=>r.offsetWidth);
const norm=s=>(s||'').toLowerCase().replace(/ё/g,"е").replace(/[^\p{L}\d]+/gu,' ').trim();
const terms=norm(arguments[0]).split(' ').filter(Boolean);
const result=rows.map((r,i)=>{
  const artist=r.querySelector('.audio_row__performers')?.textContent?.trim();
  const title=r.querySelector('.audio_row__title_inner')?.textContent?.trim();
  const text=norm(artist+' '+title);
  const hits=terms.filter(t=>text.includes(t)).length;
  return {r,artist,title,hits,i};
}).filter(x=>x.title && x.artist && terms.length && x.hits>=Math.ceil(terms.length*.7));
if(!result.length)return null;
const hit=result.sort((a,b)=>b.hits-a.hits || a.i-b.i)[0];
const button=hit.r.querySelector('.audio_row__play_btn');
if(!button)return null;
const proto=HTMLMediaElement.prototype, base=proto.play;
proto.play=function(...args){
 if(this.tagName==='AUDIO'){
   this.muted=true;
   window.orionMusic=this;
   proto.play=base;
 }
 return base.apply(this,args);
};
window.orionMusicTitle=(hit.artist+' — '+hit.title).slice(0,160);
button.click();
return true;
"""


def visit_music(browser, query, position):
    if (not isinstance(query, str) or not 1 <= len(query.strip()) <= 160 or
            not query.isprintable() or any(c in query for c in "/:\\")):
        raise ValueError("Invalid VK search")
    browser.video = hashlib.sha256(query.encode()).hexdigest()[:11]
    browser.vk = query
    browser.resume_at = position
    browser.request("POST", browser.session + "/url", {"url": "https://vk.ru/music"})
    end = time.monotonic() + 6
    while time.monotonic() < end:
        found = browser.request("POST", browser.session + "/execute/sync", {
            "script": """return location.origin==='https://vk.ru' && location.pathname==='/music'
                && !!document.querySelector('#audio_search')?.offsetWidth""", "args": []})
        if found:
            break
        time.sleep(.12)
    else:
        raise RuntimeError("VK Music search unavailable")
    element = browser.request("POST", browser.session + "/element",
                              {"using":"css selector","value":"#audio_search"})
    field = browser.session + "/element/" + element["element-6066-11e4-a52e-4f735466cecf"]
    browser.request("POST", field + "/click", {})
    browser.request("POST", field + "/clear", {})
    browser.request("POST", field + "/value", {"text": query})
    time.sleep(.85)
    for _ in range(18):
        if browser.request("POST", browser.session + "/execute/sync", {"script": SELECT, "args": [query]}):
            return
        time.sleep(.14)
    raise RuntimeError("No matching VK Music track")
