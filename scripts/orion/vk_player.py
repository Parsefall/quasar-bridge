"""Control the visible VK Music UI of the dedicated muted browser."""
import hashlib
import time

# Keep the entire queue (including library metadata) inside the tab. Only
# the currently selected title, mode and numeric position leave the tab.
VK_UI = r"""
if(location.origin!=="https://vk.ru" || !/^\/(?:music|audios-?\d+)$/.test(location.pathname))return false;
const [query,mode,index]=arguments;
const norm=s=>(s||'').toLowerCase().replace(/ё/g,"е").replace(/[^\p{L}\d]+/gu,' ').trim();
const terms=norm(query).split(" ").filter(Boolean);
const visible=(root,sel)=>[...root.querySelectorAll(sel)].filter(e=>e.offsetWidth);
const block=sel=>visible(document,sel)[0]?.closest('.CatalogBlock');
const rank=(list,caption)=>{
 let best=null,score=0;
 for(const e of list){
  const txt=norm(caption(e)), hits=terms.filter(t=>txt.includes(t)).length;
  if(!terms.length||hits<Math.ceil(.7*terms.length))continue;
  const n=hits+(txt===norm(query)?2:0);
  if(n>score){best=e;score=n}
 }
 return best;
};
const caption=r=>[r.querySelector('.audio_row__performers')?.textContent?.trim(),
                    r.querySelector('.audio_row__title_inner')?.textContent?.trim()].filter(Boolean).join(" — ");
if(!mode.startsWith("library") && document.querySelector('#audio_search')?.value!==query)return false;
const album=mode==="album" || mode==="library_album";
if(album && !window.orionSelectedAlbum){
 const root=mode==="album"?block('.CatalogSearchGlobalAlbumsHeader'):
            block('.CatalogMyPlaylistsHeader') || document;
 if(!root)return false;
 const cards=visible(root,'.audio_pl_item2');
 const hit=rank(cards,e=>e.querySelector('.audio_pl__info')?.innerText);
 if(!hit){
  // The full library uses a virtual list instead of the ten preview cards.
  // The card opens the track list. Its nested artist links navigate away.
  if(mode==='library_album' && /^\/audios-?\d+$/.test(location.pathname)){
   const entries=visible(document,'div[role=button]').filter(e=>
    e.querySelector('button') && e.querySelector('button span') &&
    e.innerText.trim().split('\n').length>=2 && !e.closest('[class*="AudioCellCompositeRowsLayout"]'));
   const card=rank(entries,e=>e.innerText.split('\n').slice(0,3).join(' '));
   if(card){
    window.orionSelectedAlbum=true;
    card.click();return false;
   }
   if(entries.length)entries.at(-1).scrollIntoView({block:'end'});
   return false;
  }
  if(mode==='library_album' && !window.orionExpanded && root!==document && cards.length){
    const show=root.querySelector('.audio_page_block__show_all_link');
    if(show){window.orionExpanded=true;show.click()}
  }
  return false;
 }
 const link=hit.querySelector('.audio_pl__title a');
 if(!link)return false;
 window.orionSelectedAlbum=true;
 link.click();return false;
}
const cells='[class*="AudioCellCompositeRowsLayout__root"]';
const rows=()=>{
 if(album){
   const dialog=visible(document,'.box_layout [role=dialog]').at(-1) || visible(document,'[role=dialog]').at(-1) || document;
   if(!dialog)return [];
   const tracks=visible(dialog,cells);
   if(tracks.length&&!window.orionFull){
    const show=visible(dialog,'button,[role=button]').find(e=>/^(показать все|show all)$/i.test(e.innerText.trim()));
    if(show){window.orionFull=Date.now();show.click();return []}
   }
   if(window.orionFull&&Date.now()-window.orionFull<950)return [];
   return tracks.filter(x=>x.querySelector('[aria-label*="прослушивани"],[aria-label*="Play"]'));
 }
 if(mode==="library"){
   return visible(document,'.audio_page__audio_rows .audio_row');
 }
 const box=block('.CatalogSearchGlobalAudiosHeader');
 if(!box)return [];
 return visible(box,'.audio_row');
};
const list=rows();
if(!list.length)return false;
let start=index;
if(mode==="track" && index===null){
 const match=rank(list,caption);
 if(!match)return false;
 start=list.indexOf(match);
}
if(start===null)start=0;
const title=e=>{
 if(!album)return caption(e);
 const parts=e.innerText.split('\n').map(s=>s.trim()).filter(s=>s&&!/^\d+(:\d+)*$/.test(s));
 return parts.slice(0,2).reverse().join(' — ');
};
if(!window.orionVKInstalled){
 const proto=HTMLMediaElement.prototype, base=proto.play;
 proto.play=function(...args){
   if(this.tagName==='AUDIO'){
     this.muted=true;
     if(window.orionSelecting){
       window.orionMusic=this;
       window.orionSelecting=false;
     }
   }
   return base.apply(this,args);
 };
 window.orionVKInstalled=true;
}
window.orionVKRows=rows;
window.orionVKStart=i=>{
 const items=rows(), row=items[i];
 if(!row)return false;
 const button=album?row.querySelector('[aria-label*="прослушивани"],[aria-label*="Play"]'):
                       row.querySelector('.audio_row__play_btn');
 const name=title(row);
 if(!button||!name)return false;
 const p=window.orionPipe;
 if(p){
  if(p.rec.state!=='inactive')p.rec.stop();
  p.track.stop();
  delete window.orionPipe;
 }
 if(window.orionMusic)window.orionMusic.pause();
 window.orionMusic=null;
 window.orionMusicTitle=name.slice(0,160);
 window.orionSelecting=true;
 button.click();
 if(mode==='library' && i>=items.length-8)items.at(-1)?.scrollIntoView({block:'end'});
 return true;
};
if(start>=list.length && mode==="library"){
 list.at(-1).scrollIntoView({block:"end"});return false;
}
if(!window.orionVKStart(start))return false;
return {index:start,count:list.length};
"""

VK_STEP = r"""
if(location.origin!=="https://vk.ru"||!window.orionVKRows)return null;
const i=arguments[0],items=window.orionVKRows();
if(i>=items.length && arguments[1])items.at(-1)?.scrollIntoView({block:"end"});
return {count:items.length,ok:i>=0 && i<items.length && window.orionVKStart(i)};
"""


def invoke(browser, script, *args):
    return browser.request("POST", browser.session + "/execute/sync",
                           {"script": script, "args": list(args)})


def visit_music(browser, query, position, mode="track", index=None):
    if (not isinstance(query, str) or not 1 <= len(query.strip()) <= 160 or
            not query.isprintable() or any(c in query for c in "/:\\") or
            mode not in ("track", "search", "album", "library", "library_album") or
            index is not None and (type(index) is not int or not 0 <= index <= 100000)):
        raise ValueError("Invalid VK search")
    browser.video = hashlib.sha256((mode + "\n" + query).encode()).hexdigest()[:11]
    browser.vk, browser.mode = query, mode
    browser.resume_at = position
    personal = mode.startswith("library")
    url = "https://vk.ru/music" + ("?section=all" if personal else "")
    browser.request("POST", browser.session + "/url", {"url": url})
    end = time.monotonic() + 14
    if not personal:
        while time.monotonic() < end:
            if invoke(browser, """return location.origin==='https://vk.ru' && location.pathname==='/music'
                    && !!document.querySelector('#audio_search')?.offsetWidth"""):
                break
            time.sleep(.12)
        else:
            raise RuntimeError("VK Music search unavailable")
        element = browser.request("POST", browser.session + "/element",
                                  {"using": "css selector", "value": "#audio_search"})
        field = browser.session + "/element/" + element["element-6066-11e4-a52e-4f735466cecf"]
        browser.request("POST", field + "/click", {})
        browser.request("POST", field + "/clear", {})
        browser.request("POST", field + "/value", {"text": query})
        time.sleep(.6)
    while time.monotonic() < end:
        selected = invoke(browser, VK_UI, query, mode, index)
        if selected:
            browser.index, browser.count = selected["index"], selected["count"]
            return
        time.sleep(.13)
    raise RuntimeError("No matching VK Music selection")


def change_track(browser, target):
    if target < 0:
        return False
    load_more = browser.mode == "library"
    for _ in range(7 if load_more else 1):
        result = invoke(browser, VK_STEP, target, load_more)
        if not result:
            return False
        browser.count = result["count"]
        if result["ok"]:
            browser.index = target
            return True
        if target < browser.count:
            return False
        time.sleep(.16)
    return False
