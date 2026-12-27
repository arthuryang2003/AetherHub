// Renders the static drafts to test/visual/shots. Usage: node test/browser/visual-shots.cjs
const {launch,sleep}=require('./cdp.cjs');const {mkdirSync}=require('node:fs');const {resolve,join}=require('node:path');const {pathToFileURL}=require('node:url');
const dir=resolve(__dirname,'../visual'),out=join(dir,'shots');mkdirSync(out,{recursive:true});
const views=[[1707,980],[1440,900],[1280,720],[390,844]];
const pages=[['home','home.html?still'],['new-task','new-task.html'],['assistants','assistants.html'],['chat','chat.html'],['download','download.html']];
const extra=[['new-task-collapsed','new-task.html?min&open',1440,900],['home-digital-human','home.html?still&scene=2',1440,1120],['chat-drawer-390x844','chat.html?drawer',390,844],['chat-temporary-390x844','chat.html?temp',390,844],['new-task-keyboard-390x480','new-task.html',390,480],['download-none','download.html?state=none',1440,900],['download-loading','download.html?state=loading',1440,900],['desktop-pairing','desktop-pairing.html?only=pairing',520,700,2],['desktop-states','desktop-pairing.html',1040,1460],['installer','installer.html',1260,1080]];
(async()=>{const b=await launch(),c=await b.context();let bad=0;
 const jobs=[...pages.flatMap(([n,u])=>views.map(([w,h])=>[`${n}-${w}x${h}`,u,w,h])),...extra];
 const run=async()=>{for(let j;(j=jobs.shift());){const [name,url,w,h,scale]=j,p=await c.page();await p.size(w,h,scale);const [f,q]=url.split('?');await p.goto(pathToFileURL(join(dir,f)).href+(q?'?'+q:''));await sleep(350);const over=await p.evaluate('document.documentElement.scrollWidth-innerWidth');if(over>0||p.problems.length){bad++;console.log('PROBLEM',name,'overflow',over,p.problems);}await p.shot(join(out,name+'.png'));await p.close();}};
 await Promise.all([run(),run(),run()]);await b.close();console.log(bad?`${bad} problem(s)`:'all drafts rendered, no overflow or script errors');process.exitCode=bad?1:0;})();
