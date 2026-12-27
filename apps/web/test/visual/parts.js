// Shared markup for the static drafts: original brand mark, icons, console frame.
const P={
 menu:'<path d="M4 7h16M4 12h16M4 17h16"/>',edit:'<path d="M12 5H6a2 2 0 0 0-2 2v11a2 2 0 0 0 2 2h11a2 2 0 0 0 2-2v-6"/><path d="M18.4 3.6a2 2 0 0 1 2.9 2.9L12.500 15.200 9 16l.8-3.500z"/>',
 grid:'<rect x="4" y="4" width="6.500" height="6.500" rx="1.500"/><rect x="13.500" y="4" width="6.500" height="6.500" rx="1.500"/><rect x="4" y="13.500" width="6.500" height="6.500" rx="1.500"/><rect x="13.500" y="13.500" width="6.500" height="6.500" rx="1.500"/>',
 chat:'<path d="M20 12a7.500 7.500 0 0 1-10.800 6.700L4.500 20l1.300-4.300A7.500 7.500 0 1 1 20 12z"/>',clock:'<circle cx="12" cy="12" r="8"/><path d="M12 7.500V12l3 2"/>',more:'<path d="M6 12h.01M12 12h.01M18 12h.01" stroke-width="2.600"/>',
 store:'<path d="M4.500 9.500 6 4.500h12l1.500 5"/><path d="M5.500 11v8.500h13V11"/><path d="M4.500 9.500a2.500 2.500 0 0 0 5 0 2.500 2.500 0 0 0 5 0 2.500 2.500 0 0 0 5 0"/>',
 pc:'<rect x="3.500" y="5" width="17" height="11" rx="2"/><path d="M9 20h6M12 16v4"/>',user:'<circle cx="12" cy="8.500" r="3.500"/><path d="M5 20c.8-3.600 3.500-5.500 7-5.500s6.200 1.900 7 5.500"/>',
 fold:'<rect x="4" y="5" width="16" height="14" rx="2.500"/><path d="M9.500 5v14"/>',up:'<path d="M12 19V5.500M6 11l6-6 6 6"/>',right:'<path d="M5 12h13.500M13 6l6 6-6 6"/>',down:'<path d="M12 4.500V16M6.500 11l5.500 5.500 5.500-5.500M5 20h14"/>',chev:'<path d="m7 10 5 5 5-5"/>',
 plus:'<path d="M12 5v14M5 12h14"/>',back:'<path d="M19 12H5.500M11 6l-6 6 6 6"/>',play:'<path d="M8 5.500v13l10.500-6.500z"/>',pause:'<path d="M8.500 5.500v13M15.500 5.500v13"/>',check:'<path d="m5 12.500 4.500 4.500L19 7.500"/>',shield:'<path d="M12 3.500 19 6v5.500c0 4.300-2.800 7.500-7 9-4.200-1.500-7-4.700-7-9V6z"/>',copy:'<rect x="9" y="9" width="11" height="11" rx="2.500"/><path d="M15 9V6.500A2.500 2.500 0 0 0 12.500 4h-6A2.500 2.500 0 0 0 4 6.500v6A2.500 2.500 0 0 0 6.500 15H9"/>',
};
const icon=n=>`<svg class="i" viewBox="0 0 24 24" aria-hidden="true">${P[n]}</svg>`;
const mark='<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.500 20.500 12 3.500l8.500 17" fill="none" stroke="#d0ff00" stroke-width="2.700" stroke-linecap="round" stroke-linejoin="round"/><circle cx="12" cy="16.200" r="2.500" fill="#d0ff00"/></svg>';
const logo=`<span class="logo">${mark}<span class="label">AetherHub</span></span>`;
document.querySelectorAll('[data-i]').forEach(e=>{e.insertAdjacentHTML('afterbegin',icon(e.dataset.i));});
document.querySelectorAll('[data-logo]').forEach(e=>{e.innerHTML=logo;});
const frame=document.querySelector('[data-console]');
if(frame){
 const on=frame.dataset.console,recent=(frame.dataset.recent||'水杯新品上架,直播开场白,三月渠道销售').split(',');
 const link=(id,i,t)=>`<a href="#" class="${on===id?'on':''}"${on===id?' aria-current="page"':''}>${icon(i)}<span class="label">${t}</span></a>`;
 frame.insertAdjacentHTML('beforebegin',`<aside class="side" aria-label="工作台导航"><div class="side-top">${logo}<button aria-label="收起侧栏" id="fold">${icon('fold')}</button></div>
 <button class="device">${icon('pc')}<div><b>我的工作电脑</b><small><i class="dot"></i>在线，空闲</small></div></button>
 <nav class="nav">${link('new','edit','新任务')}${link('mine','grid','我的应用')}${link('chat','chat','AI 对话')}${link('runs','clock','运行记录')}${link('more','more','更多')}</nav>
 <div class="recent"><h2>最近任务</h2>${recent.map(t=>`<a href="#">${t}</a>`).join('')}</div>
 <div class="side-foot">${link('market','store','应用市场')}<a href="#">${icon('user')}<span class="label">账户与积分</span><b>30</b></a></div></aside>`);
 frame.insertAdjacentHTML('afterbegin',`<div class="mobile-bar"><button aria-label="打开导航">${icon('menu')}</button>${logo}<span class="muted">30 点</span></div>`);
 const app=frame.parentElement;if(new URLSearchParams(location.search).has('min'))app.classList.add('min');
 document.getElementById('fold').onclick=()=>app.classList.toggle('min');
}
document.body.insertAdjacentHTML('beforeend','<div class="draft-tag">样稿，示例内容</div>');
