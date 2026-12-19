const $=s=>document.querySelector(s), esc=s=>String(s??"").replace(/[&<>"']/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const api=async u=>{const r=await fetch(u,{credentials:"same-origin"});if(r.status===401){location.href="/";throw 0}return r.json()};
const S={items:[],works:[],jobs:[],wish:[]};
// ---- regroupement par œuvre (maquette : côté client ; la vraie version le fera côté serveur, /api/works)
const VOL=/(?:^|[^a-z])(?:tome|vol(?:ume)?|t|book|livre|#)[ ._-]*0*([0-9]{1,4})(?:[^0-9]|$)/i;
const volOf=it=>{const b=(it.file_path||"").split("/").pop();const m=b.match(VOL)||String(it.title||"").match(VOL);return m?+m[1]:0};
const clean=s=>String(s||"").replace(/\.(cbz|cbr|epub|pdf|m4b|mp3)$/i,"").replace(/[._]+/g," ").replace(/\s*[:(\[].*$/,"").replace(/\s+(?:-\s*)?(?:tome|vol(?:ume)?|t|book|livre)\s*\.?\s*\d+.*$/i,"").replace(/\s+\d+\s*$/,"").replace(/\s+v\d+$/i,"").trim();
function workKey(it){const p=(it.file_path||"").split("/");const dir=p[p.length-2]||"";
 if(it.media_type==="manga"&&dir&&dir!=="_cibles")return "manga:"+dir.toLowerCase();
 return it.media_type+":"+clean(it.title).toLowerCase()}
function group(items){const m=new Map();for(const it of items){const k=workKey(it);let w=m.get(k);
 if(!w){const p=(it.file_path||"").split("/");w={key:k,type:it.media_type,title:it.media_type==="manga"&&p.length>1&&p[p.length-2]!=="_cibles"?p[p.length-2]:clean(it.title)||it.title,author:it.author,items:[],cover:null,last:""};m.set(k,w)}
 w.items.push(it);if(!w.cover&&it.cover_url&&it.cover_url.startsWith("/"))w.cover=it.cover_url;if((it.added_at||"")>w.last)w.last=it.added_at||"";if(!w.author&&it.author)w.author=it.author}
 for(const w of m.values()){w.vols=[...new Set(w.items.map(volOf).filter(Boolean))].sort((a,b)=>a-b)}
 return [...m.values()].sort((a,b)=>b.last.localeCompare(a.last))}
// ---- rendu
const hue=s=>{let h=0;for(const c of s)h=(h*31+c.charCodeAt(0))>>>0;return h%360};
function cover(w,extra=""){const t=esc(w.title);const bg=`hsl(${hue(w.title||"?")} 18% 22%)`;
 return `<div class="cover">${w.cover?`<img src="${esc(w.cover)}" alt="" loading="lazy">`:""}
 ${w.cover?"":`<div class="typo" style="background:${bg}"><b>${esc((w.title||"?")[0])}</b><span>${t}</span></div>`}${extra}</div>`}
function card(w,sub){const n=w.vols&&w.vols.length>1?`<span class="chip num">${w.vols.length}</span>`:"";
 return `<a class="card" href="#/oeuvre/${encodeURIComponent(w.key)}">${cover(w,n)}<div class="t">${esc(w.title)}</div>${sub?`<div class="s">${esc(sub)}</div>`:""}</a>`}
const TYPES={ebook:"Livre",manga:"Manga",audiobook:"Livre audio"};
function nav(r){document.querySelectorAll("[data-r]").forEach(a=>a.classList.toggle("on",a.dataset.r===r))}
const stalled=j=>j.stalled_since||(j.import_state==="failed")||(j.status==="error"||j.status==="failed");
const active=j=>!["completed","seeding","done"].includes(String(j.status).toLowerCase())||j.import_state==="pending"||j.import_state==="importing";
function jobRow(j){const bad=stalled(j);const days=j.stalled_since?Math.round((Date.now()/1e3-j.stalled_since)/86400):0;
 const sub=bad?(j.stalled_since?`Bloqué depuis ${days} j · aucune source`:"Échec de l'import"):(j.progress!=null?`${Math.round(j.progress)} %${j.speed?" · "+esc(j.speed):""}`:esc(j.status));
 return `<div class="li"><div class="mini">${cover({title:j.title||"?"})}</div><div class="body"><div class="tt">${esc(j.title)}</div><div class="sub ${bad?"warn":""}">${sub}</div>${!bad&&j.progress!=null?`<div class="bar"><i style="width:${Math.min(100,j.progress)}%"></i></div>`:""}</div>${bad?`<button class="btn o sm">Autre version</button>`:""}</div>`}
function home(){nav("home");const w=S.works,h=w[0];const blocked=S.jobs.filter(stalled),running=S.jobs.filter(j=>active(j)&&!stalled(j));
 const series=w.filter(x=>x.vols.length>1).slice(0,12);
 let o="";
 if(h){const hv=h.vols.length?` · Tome ${h.vols[h.vols.length-1]}`:"";
  o+=`<section class="hero">${h.cover?`<div class="bgimg" style="background-image:url('${esc(h.cover)}')"></div>`:""}<div class="in"><div class="cv">${cover(h)}</div><div><div class="kicker">Dernier arrivé</div><h2>${esc(h.title)}</h2><p>${esc(TYPES[h.type]||"")}${hv}${h.author?" · "+esc(h.author):""}</p><a class="btn p" href="#/oeuvre/${encodeURIComponent(h.key)}">Ouvrir ${h.vols.length>1?"la série":"le livre"} ›</a></div></div></section>`}
 if(blocked.length)o+=`<section class="alert"><div class="h"><span class="dot"></span>${blocked.length} à traiter</div><ul>${blocked.slice(0,3).map(j=>`<li><span>${esc(j.title)}</span><span>${j.stalled_since?"bloqué":"échec"}</span></li>`).join("")}</ul><a class="btn o sm" href="#/telechargements">Voir tout</a></section>`;
 if(running.length)o+=`<div class="rowhead"><h2>En cours</h2><a href="#/telechargements">Tout voir ›</a></div><div class="list">${running.slice(0,4).map(jobRow).join("")}</div>`;
 o+=`<div class="rowhead"><h2>Derniers ajouts</h2><a href="#/bibliotheque">Tout voir ›</a></div><div class="row">${w.slice(0,12).map(x=>card(x,TYPES[x.type])).join("")}</div>`;
 if(series.length)o+=`<div class="rowhead"><h2>Vos séries</h2><a href="#/bibliotheque?f=series">Tout voir ›</a></div><div class="row">${series.map(x=>card(x,`${x.vols.length} tomes`)).join("")}</div>`;
 const wl=S.wish.slice(0,12);if(wl.length)o+=`<div class="rowhead"><h2>Vos suivis</h2><a href="#/suivis">Tout voir ›</a></div><div class="row">${wl.map(x=>card({key:"wish:"+x.id,title:x.title,vols:[]},wishState(x).label)).join("")}</div>`;
 o+=`<p class="note">Maquette : vraies données, aucun bouton n'agit. Couvertures des mangas absentes pour l'instant (elles viennent de Kavita, il faut un relais côté serveur) : elles sont remplacées par une carte typographique.</p>`;
 $("#app").innerHTML=o}
function lib(params){nav("lib");const f=params.get("f")||"all";
 const list=S.works.filter(w=>f==="all"||(f==="series"?w.vols.length>1:w.type===f));
 const pill=(k,l)=>`<a class="pill ${f===k?"on":""}" href="#/bibliotheque?f=${k}" style="display:inline-flex;align-items:center">${l}</a>`;
 $("#app").innerHTML=`<h1 class="screen">Bibliothèque</h1><div class="pills">${pill("all","Tout")}${pill("ebook","Livres")}${pill("manga","Mangas")}${pill("audiobook","Audio")}${pill("series","Séries")}</div>
 <div class="grid">${list.map(w=>card(w,w.vols.length>1?`${w.vols.length} tomes`:"")).join("")||"<p>Rien ici encore.</p>"}</div>`}
function work(key){nav("lib");const w=S.works.find(x=>x.key===key);if(!w){$("#app").innerHTML=`<h1 class="screen">Cette œuvre n'existe plus</h1><a class="btn o" href="#/bibliotheque">Retour à la bibliothèque</a>`;return}
 const own=new Set(w.vols),max=w.vols.length?w.vols[w.vols.length-1]:0;const tiles=[];
 for(let n=1;n<=max;n++)tiles.push(own.has(n)?`<div class="vol own">${n}<small>T${n}</small></div>`:`<div class="vol miss">${n}<small>manque</small></div>`);
 if(max)tiles.push(`<div class="vol next">${max+1}<small>prochain</small></div>`);
 const miss=max-own.size;
 $("#app").innerHTML=`<section class="hero">${w.cover?`<div class="bgimg" style="background-image:url('${esc(w.cover)}')"></div>`:""}<div class="in"><div class="cv">${cover(w)}</div><div><div class="kicker">${esc(TYPES[w.type]||"")}</div><h2>${esc(w.title)}</h2><p>${esc(w.author||"")}</p><button class="btn p">♡ Suivre la série</button> <button class="btn o">Ouvrir dans Kavita ↗</button></div></div></section>
 ${max?`<div class="meter"><i style="width:${Math.round(own.size/(max+1)*100)}%"></i></div><div class="num" style="color:var(--text2);font-size:14px">${own.size} possédé${own.size>1?"s":""} · ${miss} manquant${miss>1?"s":""} · prochain : T${max+1}</div>
 <div class="rowhead"><h2>Tomes</h2></div><div class="vols">${tiles.join("")}</div>
 <div class="legend"><span>✓ possédé</span><span style="color:var(--danger)">! manquant</span><span style="color:var(--accent-text)">prochain à paraître</span></div>
 ${miss?`<p><button class="btn o" style="margin-top:16px">Chercher les ${miss} tome${miss>1?"s":""} manquant${miss>1?"s":""}</button></p>`:""}`:`<div class="rowhead"><h2>Fichier</h2></div>`}
 <div class="rowhead"><h2>Fichiers</h2></div><div class="list">${w.items.map(it=>`<div class="li"><div class="body"><div class="tt">${esc((it.file_path||"").split("/").pop())}</div><div class="sub num">${esc(String(it.file_format||"").toUpperCase())} · ${(it.file_size/1048576).toFixed(1)} Mo · ajouté le ${new Date(it.added_at).toLocaleDateString("fr-FR")}</div></div></div>`).join("")}</div>
 <p class="note">Ici, la vraie version lira les tomes dans Kavita (y compris ceux importés hors Librarr) et proposera de suivre, compléter ou retélécharger.</p>`;scrollTo(0,0)}
function wishState(x){const r=String(x.last_result||"").toLowerCase();
 if(x.active_job||/grabbed|récupéré|downloading/.test(r))return{label:"En téléchargement",cls:"dl"};
 if(x.library_item_id)return{label:"Dans la bibliothèque",cls:""};
 if(/fail|échec|error|http/.test(r))return{label:"Problème de source",cls:"bad"};
 return{label:"En attente d'une version",cls:""}}
function wish(){nav("wish");$("#app").innerHTML=`<h1 class="screen">Suivis</h1><div class="grid">${S.wish.map(x=>{const st=wishState(x);
 return `<div class="card">${cover({title:x.title},`<span class="state ${st.cls}">${st.cls==="bad"?"!":st.cls==="dl"?"⇣":x.library_item_id?"✓":"…"}</span>`)}<div class="t">${esc(x.title)}</div><div class="s">${esc(st.label)}</div></div>`}).join("")}</div>
 <p class="note">Une carte par suivi, l'état en clair. Le détail (dernière tentative, raison traduite) s'ouvre en touchant la carte, au lieu d'afficher les erreurs brutes.</p>`}
function dls(){nav("dl");const b=S.jobs.filter(stalled),a=S.jobs.filter(j=>active(j)&&!stalled(j));
 $("#app").innerHTML=`<h1 class="screen">Téléchargements</h1>${b.length?`<div class="rowhead" style="margin-top:8px"><h2>À traiter</h2></div><div class="list">${b.map(jobRow).join("")}</div>`:""}
 <div class="rowhead"><h2>En cours</h2></div><div class="list">${a.map(jobRow).join("")||`<p style="color:var(--text2)">Rien en cours.</p>`}</div>`}
function search(){nav("search");$("#app").innerHTML=`<h1 class="screen">Chercher</h1><p style="color:var(--text2)">Dans la vraie version, les résultats sont regroupés par œuvre puis par tome (« Primal Hunter › Tome 6 › 3 versions FR »), au lieu de 29 lignes « Télécharger ».</p>`;$("#q").focus()}
function route(){const [path,qs]=(location.hash.slice(1)||"/").split("?");const p=new URLSearchParams(qs||"");
 if(path.startsWith("/oeuvre/"))return work(decodeURIComponent(path.slice(8)));
 ({"/":home,"/bibliotheque":()=>lib(p),"/suivis":wish,"/telechargements":dls,"/recherche":search}[path]||home)()}
$("#q").addEventListener("keydown",e=>{if(e.key==="Enter"&&e.target.value.trim())location.href="/#search="+encodeURIComponent(e.target.value.trim())});
(async()=>{const get=u=>api(u).catch(()=>({}));
 const [b,d,wl]=await Promise.all([get("/api/library?type=all&limit=500"),get("/api/downloads"),get("/api/wishlist")]);
 S.items=b.items||[];S.works=group(S.items);S.jobs=d.downloads||d.jobs||[];S.wish=wl.items||(Array.isArray(wl)?wl:[]);
 const nb=S.jobs.filter(stalled).length,na=S.jobs.filter(active).length;const bd=$("#b-dl");if(na){bd.hidden=false;bd.textContent=na;bd.classList.toggle("red",nb>0)}
 $("#c-dl").textContent=na||"";$("#c-wish").textContent=S.wish.length||"";
 addEventListener("hashchange",route);route()})();
document.addEventListener("load",e=>{if(e.target.tagName==="IMG")e.target.classList.add("ok")},true);
document.addEventListener("error",e=>{if(e.target.tagName==="IMG")e.target.remove()},true);
