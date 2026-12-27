// Draws a window from DESKTOP_SPEC at 1 DIP = 1 CSS px, so the picture and the numbers cannot drift.
function renderWindow(host,w,opts={}){
 const S=DESKTOP_SPEC,C=n=>S.colors[n]||n,box=r=>`left:${r[0]}px;top:${r[1]}px;width:${r[2]}px;height:${r[3]}px;`;
 const x='<svg viewBox="0 0 12 12"><path d="m1 1 10 10M11 1 1 11"/></svg>',m='<svg viewBox="0 0 12 12"><path d="M1 6h10"/></svg>',gear='<svg viewBox="0 0 12 12"><circle cx="6" cy="6" r="2"/><path d="M6 .5v2M6 9.500v2M.5 6h2M9.500 6h2M2.100 2.100l1.400 1.400M8.500 8.500l1.400 1.400M9.900 2.100 8.500 3.500M3.500 8.500 2.100 9.900"/></svg>';
 const parts=[`<div class="bar">${mark}<span>AetherHub</span>${w.settings?`<i>${gear}</i>`:''}<i>${m}</i><i>${x}</i></div>`];
 if(w.step)parts.push(`<div class="step">${[1,2,3,4].map(i=>`<i class="${i<=w.step?'on':''}"></i>`).join('')}</div>`);
 for(const e of w.items){const st=box(e.rect);
  if(e.t==='mark')parts.push(mark.replace('<svg ',`<svg style="${st}" `));
  if(e.t==='card')parts.push(`<div style="${st}background:${C('card')};border:1px solid ${C('line')};border-radius:${e.radius}px;box-sizing:border-box"></div>`);
  if(e.t==='text'||e.t==='status')parts.push(`<div style="${st}font-size:${e.size}px;font-weight:${e.weight||400};line-height:${e.text.includes('\n')||e.rect[3]>40&&e.size<20?1.55:e.rect[3]/e.size};color:${e.t==='status'?C('text'):C(e.color||'text')};text-align:${e.t==='status'?'center':e.align||'left'};${e.font==='mono'?`font-family:'Cascadia Mono',Consolas,monospace;`:''}${e.strike?'text-decoration:line-through;':''}">${e.t==='status'?`<span style="display:inline-block;width:8px;height:8px;border-radius:50%;background:${C(e.color)};margin-right:8px"></span>`:''}${e.text}</div>`);
  if(e.t==='field')parts.push(`<div style="${st}background:#161616;border:1px solid ${C('lineStrong')};border-radius:12px;padding:0 14px;line-height:46px;font-size:${e.size}px;box-sizing:border-box">${e.text}</div>`);
  if(e.t==='check')parts.push(`<div style="${st}font-size:${e.size}px;line-height:24px;display:flex;gap:10px;align-items:center"><span style="width:18px;height:18px;border-radius:5px;background:${C('accent')};color:#161a00;display:grid;place-items:center">${icon('check').replace('class="i"','class="i" style="width:13px;height:13px;stroke-width:3.200"')}</span>${e.text}</div>`);
  if(e.t==='meter')parts.push(`<div style="${st}background:${C('line')};border-radius:3px;overflow:hidden"><div style="height:100%;width:${e.value*100}%;background:${C('accent')};border-radius:3px"></div></div>`);
  if(e.t==='button')parts.push(`<div class="b ${e.kind}" style="${st}box-sizing:border-box">${e.text}</div>`);
 }
 const d=document.createElement('div');d.className='win';d.style.cssText=`width:${w.size[0]}px;height:${w.size[1]}px`;d.innerHTML=parts.join('');host.append(d);return d;
}
