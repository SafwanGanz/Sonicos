'use strict';
const themeButton = document.getElementById('theme');
function showTheme() {
 const dark = document.documentElement.dataset.theme === 'dark';
 themeButton.textContent = dark ? 'Light' : 'Dark';
 themeButton.title = 'Switch to ' + themeButton.textContent.toLowerCase() + ' theme';
 themeButton.setAttribute('aria-label', themeButton.title);
}
themeButton.onclick = () => {
 const root = document.documentElement;
 root.dataset.theme = root.dataset.theme === 'dark' ? 'light' : 'dark';
 try { localStorage.setItem('sonicos.theme', root.dataset.theme); } catch {}
 showTheme();
};
showTheme();

const rulesPath='/automations';
const liveRules=()=>api(rulesPath);
const groupName=(groups,id)=>groups.find(g=>g.id===id)?.name||id;
const triggerLabel={contains:'Contains text',exact:'Exact match',regex:'Pattern match',schedule:'Schedule'};
const iconBox=(icon,color='blue')=>`<span class="symbol ${color}">${ico(icon)}</span>`;
const arrow=`<span class="arrow">${ico('next')}</span>`;
const newButton=`<button class="btn" id="create-rule">${ico('plus')} New automation</button>`;
const summaryTime=t=>new Date(t).toLocaleTimeString([], {hour:'2-digit',minute:'2-digit'});
const heading=(name,href)=>`<div class="card-h"><span>${name}</span><a href="#${href}" class="lnk">View all ${arrow}</a></div>`;
const ruleIcon=r=>r.trigger==='schedule'?iconBox('clock','purple'):iconBox('automations','blue');
const badge=r=>`<span class="badge ${r.enabled?'active':''}">${r.enabled?'Active':'Paused'}</span>`;
function wireNew(root,groups){
 $('#create-rule',root).onclick=()=>editRule(groups);
}

function chart(data,n){
 const v=data.values.slice(-n),max=Math.max(4,Math.ceil(Math.max(...v)/4)*4);
 const start=data.start+(24-n)*3600000;
 const pts=v.map((y,i)=>[i*600/(n-1),160-y*148/max]);
 let line='M'+pts[0].join(' ');
 pts.slice(1).forEach(([x,y],i)=>{const [a,b]=pts[i],m=(a+x)/2;line+=` C${m} ${b},${m} ${y},${x} ${y}`});
 return `<div class="plot"><div class="axis">${[4,3,2,1,0].map(i=>`<span>${fmtNum(max*i/4)}</span>`).join('')}</div>
 <div class="graph"><svg viewBox="0 0 600 160" preserveAspectRatio="none" role="img" aria-label="Hourly incoming messages">
 <defs><linearGradient id="fade" x2="0" y2="1"><stop stop-color="var(--accent)" stop-opacity=".24"/><stop offset="1" stop-color="var(--accent)" stop-opacity=".015"/></linearGradient></defs>
 ${[12,49,86,123,160].map(y=>`<path d="M0 ${y}H600" stroke="var(--line)" stroke-dasharray="4 4"/>`).join('')}
 <path d="${line} L600 160H0Z" fill="url(#fade)"/><path d="${line}" fill="none" stroke="var(--accent)" stroke-width="3" vector-effect="non-scaling-stroke"/>
 </svg>${pts.map(([x,y],i)=>`<button type="button" class="point" style="left:${x/6}%;top:${y/1.6}%" aria-label="${summaryTime(start+i*3600000)} · ${v[i]} messages"><span>${summaryTime(start+i*3600000)} · ${v[i]}</span></button>`).join('')}
 <div class="ticks">${Array.from({length:5},(_,i)=>`<span>${i===4?'Now':summaryTime(start+Math.round(i*(n-1)/4)*3600000)}</span>`).join('')}</div></div></div>`
}


views.overview=root=>{
 root.innerHTML=head('','Overview','Monitor your bot and manage group activity.',newButton)+`
 <div id="metrics">${skelTiles(4)}</div>
 <div class="overview-grid">
  <section class="card traffic"><div class="card-h">Message activity<select id="range" aria-label="Chart time range"><option value="24">Last 24 hours</option><option value="12">Last 12 hours</option><option value="6">Last 6 hours</option></select></div><div id="traffic">${skel(4)}</div></section>
  <section class="account" data-theme="brand" id="account"></section>
  <section class="card recent">${heading('Recent activity','logs')}<div id="activity">${skel(4)}</div></section>
  <section class="card">${heading('Automations','automations')}<div id="featured">${skel(3)}</div></section>
  <section class="card services"><div class="card-h">Service health</div><div id="services"></div></section>
 </div>`;
 const featured=$('#featured');let groups=null,rules=null,traffic,s=state.status;
 $('#create-rule').disabled=true;
 function paint(){
 if(!s||!featured.isConnected)return;
 const n=+$('#range').value;
 const metric=(label,value,icon,tone)=>`<div class="tile">${iconBox(icon,tone)}<div><small>${label}</small><strong>${value}</strong></div></div>`;
 $('#metrics').innerHTML=metric('Incoming · '+n+'h',traffic?fmtNum(traffic.values.slice(-n).reduce((a,b)=>a+b,0)):'—','message','blue')+
 metric('Active groups',groups?groups.filter(g=>g.bot_enabled!==false).length:'—','groups','green')+
 metric('Active rules',rules?rules.filter(r=>r.enabled).length:'—','automations','purple')+
 metric('Connected time',s.connected?fmtDur(connectedSeconds(s)):'—','clock','gold');
 const a=s.account;
 $('#account').innerHTML=`<div class="account-label">${ico('connection')} WhatsApp account</div><strong>${esc(a?.name||a?.phone||'No account linked')}</strong><span>${esc(a?.name?a?.phone||'':s.connected?'Linked device':'Pair your device to start')}</span><div class="account-foot"><span><i class="dot ${s.connected?'ok':'warn'}"></i> ${s.connected?'Connected':'Offline'}</span><a href="#connection">${s.connected?'Manage':'Connect'} ${arrow}</a></div>`;
 $('#services').innerHTML=s.health.map(h=>`<div><i class="dot ${h.status==='ok'?'ok':'warn'}"></i><b>${esc(h.name)}</b><small>${esc(h.detail||h.status)}</small></div>`).join('');
 }
 function draw(){if(!featured.isConnected)return;$('#traffic').innerHTML=traffic?chart(traffic,+$('#range').value):empty('Traffic unavailable');paint()}
 $('#range').onchange=draw;
 async function loadTraffic(){traffic=await api('/traffic').catch(()=>null);draw()}
 async function activity(){
 const el=$('#activity');if(!el||!featured.isConnected)return;
 try{const rows=items(await api('/logs?page=1&page_size=5'));
 el.innerHTML=rows.map(r=>`<div class="entry">${iconBox(({command:'commands',connection:'connection',moderation:'moderation',group:'groups'})[r.type]||'logs', r.level==='warning'?'gold':r.level==='error'?'red':'gray')}<div>${esc(r.message)}<small>${esc(r.type||'Event')}</small></div><time>${esc(summaryTime(r.ts))}</time></div>`).join('')||empty('No recent events')}
 catch(e){errBox(el,e,activity)}
 }
 Promise.all([api(EP.groups).catch(()=>null),liveRules().catch(()=>null)]).then(([g,r])=>{
 if(!$('#featured')||$('#featured')!==featured)return;
 groups=g?items(g):null;rules=r;
 $('#featured').innerHTML=rules?.slice(0,4).map(r=>`<a class="entry" href="#automations">${ruleIcon(r)}<div>${esc(r.name)}<small>${esc(groupName(groups||[],r.group))}</small></div>${badge(r)}</a>`).join('')||empty(r?'No automations yet':'Rules unavailable',r?'Create a reply or recurring announcement.':'');
 if(groups&&rules){wireNew(root,groups);$('#create-rule').disabled=false}
 paint()
 });
 const off=bus.on('status',next=>{s=next;paint()}),offAct=bus.on('activity',debounce(activity,400));
 refreshStatus().catch(()=>{});activity();loadTraffic();
 const timer=setInterval(loadTraffic,60000);
 const clock=setInterval(()=>{const node=$('#metrics .tile:last-child strong');if(node&&s?.connected)node.textContent=fmtDur(connectedSeconds(s))},1000);
 return ()=>{off();offAct();clearInterval(timer);clearInterval(clock)}
};

const repeatLabel=sec=>sec%86400===0?sec/86400+'d':sec%3600===0?sec/3600+'h':sec/60+'m';
const describe=r=>r.trigger==='schedule'?'Every '+repeatLabel(r.interval)+' · '+new Date(r.next*1000).toLocaleString():triggerLabel[r.trigger]+' · '+r.pattern;
views.automations=async root=>{
 root.innerHTML=head('','Automations','Create group replies and recurring announcements.',newButton)+`<div id="rule-list">${skel(6)}</div>`;
 $('#create-rule').disabled=true;
 const list=$('#rule-list');
 let groups,rules;
 try{[groups,rules]=await Promise.all([api(EP.groups).then(items),liveRules()])}catch(e){errBox(list,e,route);return}
 if(!list.isConnected)return;
 wireNew(root,groups);$('#create-rule').disabled=false;
 list.innerHTML=`<div class="toolbar"><input aria-label="Search rules" id="search-rules" type="search" placeholder="Search by name, group or trigger"><select aria-label="Rule status" id="filter-rules"><option value="all">All statuses</option><option value="active">Active</option><option value="paused">Paused</option></select></div>
 <div class="card rules"><div class="rule-row labels"><span>Automation</span><span>Trigger</span><span>Runs</span><span>Status</span><span>Actions</span></div><div id="results"></div></div>
 <p class="muted note">Looking for existing chat rules? Manage FAQ replies in <a href="#groups">Groups</a> and reminders with your bot’s reminders command.</p>`;
 function render(){
 const query=$('#search-rules').value.toLowerCase(),status=$('#filter-rules').value;
 const visible=rules.filter(r=>[r.name,groupName(groups,r.group),describe(r)].join(' ').toLowerCase().includes(query)&&(status==='all'||r.enabled===(status==='active')));
 $('#results').innerHTML=visible.map((r,i)=>`<div class="rule-row"><button class="entry" data-edit="${i}">${ruleIcon(r)}<span>${esc(r.name)}<small>${esc(groupName(groups,r.group))}</small></span></button><span>${esc(describe(r))}</span><span class="count" title="Claims, including skipped or failed deliveries">${fmtNum(r.runs)}</span><span class="actions">${sw('rule-'+i,r.enabled,`aria-label="Enable ${esc(r.name)}"`)}${r.enabled?'Active':'Paused'}</span><div class="actions"><button class="btn ghost sm" data-edit="${i}">Edit</button><button class="remove" data-del="${i}" aria-label="Delete ${esc(r.name)}">×</button></div></div>`).join('')||empty(rules.length?'No matching rules':'No automations yet',rules.length?'Change the search or filter.':'Choose New automation to get started.');
 $$('[data-edit]',list).forEach(el=>el.onclick=()=>editRule(groups,visible[el.dataset.edit]));
 $$('[data-del]',list).forEach(el=>el.onclick=async()=>{
 const rule=visible[el.dataset.del];
 if(!await confirmDialog({title:'Delete automation?',body:rule.name+' will be permanently removed.',danger:true,confirmText:'Delete'}))return;
 try{await api(rulesPath,{method:'DELETE',body:{rule}});rules=rules.filter(x=>x.id!==rule.id);render();toast('Automation deleted','ok')}catch(e){toast(e.message,'err')}
 });
 $$('.sw input',list).forEach((input,i)=>input.onchange=async()=>{
 const rule=visible[i];input.disabled=true;
 try{await api(rulesPath,{method:'POST',body:{rule:{...rule,enabled:input.checked}}});rules=await liveRules();render();toast(input.checked?'Automation enabled':'Automation paused','ok')}
 catch(e){input.checked=rule.enabled;input.disabled=false;toast(e.message,'err')}
 })
 }
 $('#search-rules').oninput=render;$('#filter-rules').onchange=render;render()
};

function editRule(groups,initial){
 if(!groups.length&&!initial){openModal('<h3>No groups available</h3><p>Connect WhatsApp and join a group before creating an automation.</p><button class="btn" onclick="this.closest(\'dialog\').close()">Close</button>');return}
 const r=initial||{name:'',enabled:true,trigger:'contains',condition:'any',text:'',pattern:'',cooldown:60,interval:86400,next:Math.floor(Date.now()/1000)+3600,group:groups[0].id};
 const options=(values,key)=>Object.entries(values).map(([v,l])=>`<option value="${esc(v)}" ${key===v?'selected':''}>${esc(l)}</option>`).join('');
 const start=new Date((r.next||Date.now()/1000+3600)*1000);
 const local=new Date(+start-start.getTimezoneOffset()*60000).toISOString().slice(0,16);
 const field=(label,input)=>`<label>${label}${input}</label>`;
 const groupOptions=Object.fromEntries(groups.map(g=>[g.id,g.name||g.id]));
 if(!groupOptions[r.group])groupOptions[r.group]=r.group;
 const sec=r.interval||86400,unit=[86400,3600,60].find(n=>sec%n===0)||60;
 const m=openModal(`<form id="builder">
 <div class="builder-head"><div>${iconBox('automations','purple')}<h3>${initial?'Edit automation':'New automation'}</h3></div><button type="button" class="remove" aria-label="Close" data-close>×</button></div>
 <div class="builder-main"><div class="steps">
 <div class="row2">${field('Rule name',`<input required maxlength="80" type="text" name="name" placeholder="e.g. Share group rules" value="${esc(r.name)}">`)}${field('WhatsApp group',`<select name="group">${options(groupOptions,r.group)}</select>`)}</div>
 <section><h4><i>1</i>When</h4>
 ${field('Trigger',`<select name="trigger">${options(triggerLabel,r.trigger)}</select>`)}
 <div id="match-fields">${field('Match text or pattern',`<input type="text" maxlength="240" name="pattern" placeholder="e.g. rules" value="${esc(r.pattern)}" required>`)}</div>
 <div id="time-fields" class="row2">${field('First run · local time',`<input name="start" type="datetime-local" required value="${local}">`)}${field('Repeat every',`<span class="interval"><input name="interval" aria-label="Repeat interval" type="number" min="1" max="525600" value="${sec/unit}" required><select name="unit" aria-label="Repeat unit">${options({60:'Minutes',3600:'Hours',86400:'Days'},String(unit))}</select></span>`)}</div><p id="time-hint" class="hint">Starts in your local time zone. Repeats at fixed intervals of at least 10 minutes.</p></section>
 <section id="conditions"><h4><i>2</i>Only if</h4><div class="row2">
 ${field('Condition',`<select name="condition">${options({any:'Any eligible message',mention:'Bot is mentioned',reply:'Reply to a message'},r.condition)}</select>`)}
 ${field('Cooldown (seconds)',`<input required type="number" min="5" max="86400" name="cooldown" value="${r.cooldown||60}">`)}</div></section>
 <section><h4><i id="action-step">3</i>Then</h4>${field('<span id="action-label">Reply with</span>',`<textarea name="text" maxlength="2000" required placeholder="Write the message…">${esc(r.text)}</textarea>`)}<button class="lnk" type="button" id="insert">+ Insert sender name</button></section>
 </div><aside class="tester"><h4>Test automation</h4><p>Preview only. No messages will be sent.</p>
 <div id="sample-fields">${field('Sample message','<input name="sample" type="text" placeholder="What are the rules?">')}
 <label><input name="mention" type="checkbox"> Bot is mentioned</label><label><input name="reply" type="checkbox"> Reply to a message</label></div>
 <button class="btn ghost" type="button" id="test">Run test</button><div id="test-result" aria-live="polite"></div></aside></div>
 <div role="alert" id="rule-error"></div><div class="builder-foot"><label class="actions">${sw('enable-rule',r.enabled,'aria-label="Enable automation"')} Enabled</label><div class="actions"><button type="button" class="btn ghost" data-close>Cancel</button><button class="btn" type="submit">Save automation</button></div></div>
 </form>`);
 m.classList.add('editor');m.setAttribute('aria-label', initial?'Edit automation':'New automation');m.onclose=()=>{m.classList.remove('editor');m.removeAttribute('aria-label');m.onclose=null};
 const f=$('#builder'),els=f.elements,el=n=>els.namedItem(n);
 $$('[data-close]',m).forEach(b=>b.onclick=()=>m.close());
 function change(){
 const scheduled=el('trigger').value==='schedule';
 for(const [id,hide] of Object.entries({'time-fields':!scheduled,'match-fields':scheduled,conditions:scheduled,'sample-fields':scheduled,insert:scheduled})){
 const block=$('#'+id);block.hidden=hide;$$('input,select',block).forEach(i=>i.disabled=hide)
 }
 $('#time-hint').hidden=!scheduled;
 el('interval').min=el('unit').value==='60'?10:1;el('interval').max=Math.floor(31536000/+el('unit').value);
 $('#action-step').textContent=scheduled?2:3;$('#action-label').textContent=scheduled?'Send to group':'Reply with';
 $('#test-result').textContent='';$('#rule-error').textContent=''
 }
 change();f.oninput=change;
 $('#insert').onclick=()=>{const t=el('text');t.setRangeText('{{sender}}',t.selectionStart,t.selectionEnd,'end');t.focus();change()};
 async function submit(preview){
 if(!f.reportValidity())return;
 const data=Object.fromEntries(new FormData(f));
 const rule={...r,...Object.fromEntries(['name','group','text','trigger','pattern','condition'].map(k=>[k,data[k]||''])),enabled:$('#enable-rule').checked,cooldown:+data.cooldown||0,interval:+data.interval*+data.unit||0,next:Date.parse(data.start)/1000||0};
 if(rule.trigger==='schedule' && rule.text.includes('{{sender}}')){$('#rule-error').textContent='Remove the sender placeholder from scheduled announcements.';return}
 const sample={text:data.sample||'',sender:'Alex',mention:!!data.mention,reply:!!data.reply};
 const btn=preview?$('#test'):$('button[type=submit]',f);
 btn.disabled=true;
 try{
 const result=await api(rulesPath,{method:'POST',body:{rule,sample,preview}});
 if(!m.open||!f.isConnected)return;
 if(preview){$('#test-result',m).innerHTML=result.matched?`<strong>${rule.trigger==='schedule'?'Scheduled message':'Message matched'}</strong><div>${esc(result.message)}</div>`:'No match. Check your trigger and conditions.';return}
 m.close();toast('Automation saved','ok');if(location.hash==='#automations')route();else location.hash='automations'
 }catch(e){$('#rule-error',m).textContent=e.message}finally{btn.disabled=false}
 }
 $('#test').onclick=()=>submit(true);f.onsubmit=e=>{e.preventDefault();submit(false)}
}

// Demo records live only in this tab and never reach WhatsApp.
let demoRules;
function demoConsole(path,method,body){
 if(path==='/traffic')return {start:Math.floor(Date.now()/3600000)*3600000-23*3600000,values:[30,39,34,54,61,44,48,74,88,64,59,76,72,106,120,91,80,93,129,138,116,109,135,149]};
 if(!demoRules)demoRules=[['Group guidelines','contains','rules','Please read the pinned guidelines, {{sender}}.'],['Weekly check-in','schedule','','What are your plans for the week?'],['Meeting link','exact','meeting','See the pinned invite.'],['Event details','contains','event','Doors open at 7 PM.']].map(([name,trigger,pattern,text],i)=>({id:'demo'+i,name,trigger,pattern,text,group:M.groups[i].id,enabled:i!==2,condition:'any',interval:i===1?604800:0,next:Math.floor(Date.now()/1000)+7200,cooldown:60,runs:[82,12,7,45][i]}));
 if(method==='GET')return demoRules.slice();
 const {rule:r,preview,sample:s}=body;
 if(method==='DELETE'){demoRules=demoRules.filter(x=>x.id!==r.id);return {}}
 if(r.trigger==='regex')throw new Error('Regular expressions require the Go backend. Use Contains text in this demo.');
 if(preview){
 const a=s.text.toLowerCase().trim(),b=r.pattern.toLowerCase().trim();
 return {matched:r.trigger==='schedule'||((r.trigger==='exact'?a===b:a.includes(b))&&(r.condition==='any'||s[r.condition])),message:r.text.replaceAll('{{sender}}','Alex')}
 }
 if(r.id)demoRules=demoRules.map(x=>x.id===r.id?r:x);
 else demoRules.unshift({...r,id:hex(12),runs:0});
 return {}
}


// Photo editing stays in the browser, including in the standalone demo.
views.studio=root=>{
 const adjustments=[['brightness','Brightness',40,160,100],['contrast','Contrast',40,180,100],['saturate','Saturation',0,200,100],['blur','Blur',0,20,0]];
 root.innerHTML=head('','Media studio','Edit a photo on this device. Your file stays in this browser.',
 '<button class="btn ghost" id="choose">Open image</button><button class="btn" id="export" disabled>Export PNG</button>')+`
 <div class="studio-layout">
 <div class="card photo-area">
 <input hidden id="local-file" type="file" accept="image/jpeg,image/png,image/webp">
 <div class="canvas-wrap" id="drop">
 <button id="pick-photo">${iconBox('studio')}<b>Drop a photo or browse files</b><small>JPEG, PNG or WebP · up to 20 MiB</small></button>
 <canvas id="photo" hidden aria-label="Edited image preview"></canvas>
 </div>
 <div class="photo-foot"><span id="dimensions" class="muted">No image selected</span><button class="lnk" id="discard" hidden>Remove image</button></div>
 </div>
 <div class="card photo-tools"><div class="card-h">Adjustments<button id="defaults" class="lnk">Reset</button></div>
 <fieldset disabled>${adjustments.map(([id,label,min,max,value])=>`<label>${label}<output for="${id}"></output><input type="range" id="${id}" min="${min}" max="${max}" value="${value}"></label>`).join('')}
 <div class="actions"><button id="rotate" class="btn ghost sm">Rotate 90°</button><label><input type="checkbox" id="crop"> Square crop</label></div>
 <label>Watermark<input type="text" maxlength="64" placeholder="Optional text" id="mark"></label>
 </fieldset></div></div>
 <div class="card studio-guide"><div class="card-h">More tools in WhatsApp</div><p class="muted">Reply to media with the commands below. Replace ! with your configured prefix.</p>
 <div class="guide-grid">${[['Photos','!meme Top | Bottom','!palette','!collage','!upscale'],['Video','!trim 0:05 0:15','!speed 1.5','!reverse','!thumbnail 3'],['Audio','!normalize','!denoise','!8d','!ringtone']].map(([title,...list])=>`<div><b>${title}</b>${list.map(t=>`<code>${t}</code>`).join('')}</div>`).join('')}</div></div>`;
 const node=id=>$('#'+id,root),file=node('local-file'),canvas=node('photo'),drop=node('drop'),tools=$('fieldset',root);
 let bitmap,angle=0,frame,version=0;
 function reset(){
 angle=0;
 for(const [id,,,,value] of adjustments)node(id).value=value;
 node('crop').checked=false;node('mark').value='';draw()
 }
 function draw(){
 cancelAnimationFrame(frame);
 for(const [id] of adjustments)node(id).previousElementSibling.value=node(id).value+(id==='blur'?' px':'%');
 if(!bitmap)return;
 const square=node('crop').checked,side=Math.min(bitmap.width,bitmap.height);
 const sw=square?side:bitmap.width,sh=square?side:bitmap.height;
 const scale=Math.min(1,2400/Math.max(sw,sh)),w=Math.max(1,Math.round(sw*scale)),h=Math.max(1,Math.round(sh*scale));
 canvas.width=angle%2?h:w;canvas.height=angle%2?w:h;
 const g=canvas.getContext('2d');
 g.save();g.translate(canvas.width/2,canvas.height/2);g.rotate(angle*Math.PI/2);
 g.filter=adjustments.map(([id])=>id+'('+node(id).value+(id==='blur'?'px':'%')+')').join(' ');
 g.drawImage(bitmap,(bitmap.width-sw)/2,(bitmap.height-sh)/2,sw,sh,-w/2,-h/2,w,h);g.restore();
 const mark=node('mark').value.trim();
 if(mark){
 const size=Math.min(canvas.width*.045,canvas.height*.12);
 g.font='bold '+size+'px sans-serif';g.textAlign='right';g.fillStyle='white';g.shadowColor='#111';g.shadowBlur=size*.22;
 g.fillText(mark,canvas.width-size*.6,canvas.height-size*.65,canvas.width*.9)
 }
 node('dimensions').textContent=canvas.width+' × '+canvas.height+' px · PNG';
 }
 function clear(){
 version++;cancelAnimationFrame(frame);bitmap?.close();bitmap=null;file.value='';
 canvas.width=canvas.height=0;tools.disabled=canvas.hidden=node('discard').hidden=node('export').disabled=true;
 node('pick-photo').hidden=false;node('dimensions').textContent='No image selected'
 }
 async function load(f){
 if(!f)return;
 const ticket=++version;
 if(!['image/jpeg','image/webp','image/png'].includes(f.type)||f.size>20*1024*1024)return toast('Choose a JPEG, PNG or WebP up to 20 MiB.','err');
 try{
 const next=await createImageBitmap(f);
 if(ticket!==version||!canvas.isConnected){next.close();return}
 if(next.width*next.height>32000000){next.close();return toast('Choose an image under 32 megapixels.','err')}
 bitmap?.close();bitmap=next;
 tools.disabled=canvas.hidden=node('discard').hidden=node('export').disabled=false;
 node('pick-photo').hidden=true;reset()
 }catch{toast('Could not decode that image.','err')}
 }
 node('pick-photo').onclick=node('choose').onclick=()=>file.click();
 file.onchange=()=>{load(file.files[0]);file.value=''};
 drop.ondragover=e=>{e.preventDefault();drop.classList.add('over')};
 drop.ondragleave=()=>drop.classList.remove('over');
 drop.ondrop=e=>{e.preventDefault();drop.classList.remove('over');load(e.dataTransfer.files[0])};
 node('rotate').onclick=()=>{angle=(angle+1)%4;draw()};
 tools.oninput=()=>{cancelAnimationFrame(frame);frame=requestAnimationFrame(draw)};
 node('defaults').onclick=reset;node('discard').onclick=clear;
 node('export').onclick=()=>{
 draw();canvas.toBlob(blob=>{
 if(!blob)return toast('Export failed.','err');
 const a=document.createElement('a');a.href=URL.createObjectURL(blob);a.download='sonicos-edit.png';a.click();setTimeout(()=>URL.revokeObjectURL(a.href),10000)
 },'image/png')
 };
 reset();
 return ()=>{version++;cancelAnimationFrame(frame);bitmap?.close()}
};

views.community=async root=>{
 root.innerHTML=head('','Community','Follow group challenges, weekly points and member progress.')+`
 <div class="toolbar"><select aria-label="Group" id="score-group"></select><select aria-label="Ranking period" id="period"><option value="weekly">This week</option><option value="all">All time</option></select></div>
 <div class="studio-layout"><section class="card"><div class="card-h">XP leaderboard</div><div id="board">${skel(4)}</div></section>
 <section class="card"><div class="card-h">Group challenges</div>
 ${[['quiz','General knowledge'],['mathquiz','Quick maths'],['flag','Name the country'],['scramble','Word scramble'],['emojiquiz','Emoji puzzle']].map(([cmd,title])=>`<div class="toggle-row"><span>${title}</span><code>!${cmd}</code></div>`).join('')}
 <p class="muted">Start a round in WhatsApp. The first correct <code>!answer</code> within 90 seconds wins 10 XP.</p>
 <p class="muted">Messages earn 1 XP per minute. Weeks start Monday at 00:00 UTC. Use your configured command prefix.</p></section></div>`;
 const group=$('#score-group'),period=$('#period'),board=$('#board');
 let version=0;
 async function refresh(){
 const current=++version,weekly=period.value==='weekly';
 board.innerHTML=skel(3);
 try{
 const {enabled,players}=await api('/community?group='+enc(group.value)+'&period='+period.value);
 if(!board.isConnected||current!==version)return;
 if(!enabled){board.innerHTML=empty('Community is off','A group admin can send !community on in WhatsApp to enable games and scoring.');return}
 if(!players?.length){board.innerHTML=empty('No scores yet','Chat or win a challenge to earn XP.');return}
 const points=p=>weekly?p.weekly:p.xp;
 let rank=0;
 board.innerHTML=players.map((player,i)=>{
 if(!i||points(player)!==points(players[i-1]))rank=i+1;
 return `<div class="entry score"><span class="symbol ${rank===1?'gold':'gray'}">${rank}</span><div>${esc(player.name||'Group member')}<small>Level ${Math.floor(player.xp/100)+1} · ${player.wins} lifetime wins</small></div><b>${fmtNum(points(player))} XP</b></div>`
 }).join('')
 }catch(e){if(current===version)errBox(board,e,refresh)}
 }
 try{
 const groups=items(await api(EP.groups));
 if(!group.isConnected)return;
 if(!groups.length){board.innerHTML=empty('No groups available','Link WhatsApp to see groups.');return}
 group.innerHTML=groups.map(g=>`<option value="${esc(g.id)}">${esc(g.name||g.id)}</option>`).join('');
 group.onchange=period.onchange=refresh;refresh()
 }catch(e){errBox(board,e,route)}
};

