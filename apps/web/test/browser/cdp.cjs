// Zero-dependency Chrome driver over CDP, using Node 22's WebSocket. Fresh temporary profile each run.
const {spawn}=require('node:child_process');const {mkdtempSync,rmSync,existsSync,writeFileSync}=require('node:fs');const {tmpdir}=require('node:os');const {join}=require('node:path');
const candidates=[process.env.CHROME_PATH,'C:/Program Files/Google/Chrome/Application/chrome.exe','C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe','/usr/bin/google-chrome','/usr/bin/chromium'].filter(Boolean);
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
async function launch(profileRoot=tmpdir(),extraArgs=[]){
 const bin=candidates.find(existsSync);if(!bin)throw new Error('Set CHROME_PATH to a Chromium browser.');
 const dir=mkdtempSync(join(profileRoot,'aether-cdp-'));
 const child=spawn(bin,['--headless=new','--remote-debugging-port=0',`--user-data-dir=${dir}`,'--no-first-run','--no-default-browser-check','--disable-extensions','--disable-background-networking','--hide-scrollbars','--mute-audio',...extraArgs,'about:blank'],{stdio:['ignore','ignore','pipe']});
 const endpoint=await new Promise((ok,no)=>{let log='';const t=setTimeout(()=>no(new Error('Chrome did not start')),20000);child.stderr.on('data',d=>{log+=d;const m=/ws:\/\/\S+/.exec(log);if(m){clearTimeout(t);ok(m[0]);}});});
 const ws=new WebSocket(endpoint);await new Promise((ok,no)=>{ws.onopen=ok;ws.onerror=no;});
 let id=0;const waits=new Map(),subs=new Set();
 ws.onmessage=({data})=>{const m=JSON.parse(data);if(m.id){const w=waits.get(m.id);waits.delete(m.id);m.error?w.no(new Error(`${w.method}: ${m.error.message}`)):w.ok(m.result);}else for(const s of subs)s(m);};
 const send=(method,params={},sessionId)=>new Promise((ok,no)=>{const n=++id;waits.set(n,{ok,no,method});ws.send(JSON.stringify({id:n,method,params,sessionId}));});
 async function context(){const {browserContextId}=await send('Target.createBrowserContext');return {page:()=>page(browserContextId),cookies:async()=>(await send('Storage.getCookies',{browserContextId})).cookies};}
 async function page(browserContextId){
  const {targetId}=await send('Target.createTarget',{url:'about:blank',browserContextId});const {sessionId}=await send('Target.attachToTarget',{targetId,flatten:true});
  const s=(m,p)=>send(m,p,sessionId),problems=[],requests=[];
  subs.add(m=>{if(m.sessionId!==sessionId)return;if(m.method==='Runtime.exceptionThrown')problems.push(m.params.exceptionDetails.exception?.description||m.params.exceptionDetails.text);if(m.method==='Runtime.consoleAPICalled'&&m.params.type==='error')problems.push(m.params.args.map(a=>a.value||a.description).join(' '));if(m.method==='Network.requestWillBeSent')requests.push({requestId:m.params.requestId,method:m.params.request.method,url:m.params.request.url,headers:m.params.request.headers});});
  await Promise.all([s('Page.enable'),s('Runtime.enable'),s('Network.enable')]);
  const evaluate=async code=>{const r=await s('Runtime.evaluate',{expression:code,awaitPromise:true,returnByValue:true,userGesture:true});if(r.exceptionDetails)throw new Error(r.exceptionDetails.exception?.description||r.exceptionDetails.text);return r.result.value;};
  const p={problems,requests,evaluate,cdp:s,
   size:(width,height,scale=1)=>s('Emulation.setDeviceMetricsOverride',{width,height,screenWidth:width,screenHeight:height,deviceScaleFactor:scale,mobile:width<600}),
   reduce:()=>s('Emulation.setEmulatedMedia',{features:[{name:'prefers-reduced-motion',value:'reduce'}]}),
   async goto(url){await s('Page.navigate',{url});await p.until('document.readyState==="complete"');},
   async until(code,label=code,ms=10000){const end=Date.now()+ms;for(;;){let v;try{v=await evaluate(code);}catch{}if(v)return v;if(Date.now()>end)throw new Error(`Timed out: ${label}`);await sleep(40);}},
   text:t=>p.until(`document.body?.innerText.includes(${JSON.stringify(t)})`,`text "${t}"`),
   gone:t=>p.until(`!document.body?.innerText.includes(${JSON.stringify(t)})`,`no text "${t}"`),
   async click(name){const pos=await p.until(`(()=>{const n=${JSON.stringify(name)};const scope=[...document.querySelectorAll('dialog[open]')].pop()||document;const all=[...scope.querySelectorAll('button,a,summary,label,[role=tab]')].filter(e=>e.getClientRects().length&&!e.disabled);const e=all.find(e=>(e.getAttribute('aria-label')||e.innerText).trim()===n)||all.find(e=>(e.getAttribute('aria-label')||e.innerText).includes(n));if(!e)return null;e.scrollIntoView({block:'center'});const r=e.getBoundingClientRect();return {x:r.x+Math.min(r.width/2,60),y:r.y+r.height/2}})()`,`button "${name}"`);for(const type of ['mousePressed','mouseReleased'])await s('Input.dispatchMouseEvent',{type,...pos,button:'left',clickCount:1});},
   focus:sel=>p.until(`(()=>{const e=document.querySelector(${JSON.stringify(sel)});e?.focus();return !!e&&document.activeElement===e})()`,`focus ${sel}`),
   type:text=>s('Input.insertText',{text}),
   async key(key,mod=0){const codes={Enter:13,Tab:9,Escape:27,Backspace:8};for(const type of ['keyDown','keyUp'])await s('Input.dispatchKeyEvent',{type,key,code:key,windowsVirtualKeyCode:codes[key]||key.toUpperCase().charCodeAt(0),modifiers:mod,...(key==='Enter'&&type==='keyDown'?{text:'\r'}:{})});},
   async shot(file,full=false){const r=await s('Page.captureScreenshot',{format:'png',captureBeyondViewport:full});writeFileSync(file,Buffer.from(r.data,'base64'));},
   close:()=>send('Target.closeTarget',{targetId}),bringToFront:()=>s('Page.bringToFront')};
  return p;
 }
 return {context,async close(){await send('Browser.close').catch(()=>{});await Promise.race([new Promise(r=>child.once('exit',r)),sleep(3000)]);child.kill();try{rmSync(dir,{recursive:true,force:true,maxRetries:5,retryDelay:200});}catch{}}};
}
module.exports={launch,sleep};
