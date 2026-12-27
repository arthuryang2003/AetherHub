'use client';

import {ArrowDown, ArrowRight, AudioLines, AudioWaveform, Box, Bot, Braces, Clapperboard, Command, Cpu, ExternalLink, LayoutGrid, MessageCircle, Search, Sparkles, X} from 'lucide-react';
import {FormEvent, useEffect, useRef, useState} from 'react';
import {App, units, LegacyRecommendation} from './api-client';
import {candidates,categoryName,categoryOf,isOwnGpuApp} from './catalog';

export type MarketFilter = {query:string;category:string};

export function Market({apps, loaded, problem, load, open, launchOwned, ownedAvailable, openChat, openNodes, ask, assistant, choose, filter, setFilter}: {apps:App[];loaded:boolean;problem:string;load:()=>void;open:(app:App)=>void;launchOwned:(app:App)=>void;ownedAvailable:boolean;openChat:()=>void;openNodes:()=>void;ask:(query:string)=>void;assistant:{busy:boolean;error:string;result:LegacyRecommendation|null};choose:(rec:LegacyRecommendation)=>void;filter:MarketFilter;setFilter:(value:MarketFilter)=>void}) {
  const {query,category}=filter;
  const [askText,setAskText]=useState('');
  const search=useRef<HTMLInputElement>(null);
  const catalog=useRef<HTMLElement>(null);
  useEffect(()=>{const key=(event:KeyboardEvent)=>{if((event.metaKey||event.ctrlKey)&&event.key.toLowerCase()==='k'){event.preventDefault();search.current?.focus();}};window.addEventListener('keydown',key);return()=>window.removeEventListener('keydown',key);},[]);
  const live=apps.find(app=>app.kind==='live');
  const categories=['all',...new Set([...apps.map(categoryOf),...candidates.map(app=>app.category)])];
  const normalized=query.trim().toLowerCase();
  const term=(value:string)=>!normalized||value.toLowerCase().includes(normalized);
  const matches=apps.filter(app=>(category==='all'||categoryOf(app)===category)&&term(`${app.name} ${app.description} ${app.id} ${categoryName(categoryOf(app))} ${app.kind==='live'?'LiveTalking 数字人 直播 视频 GPU':app.id==='copywriter'?'文案 营销 商品 内容 CPU':''}`));
  const roadmap=candidates.filter(app=>(category==='all'||app.category===category)&&term(`${app.name} ${app.project} ${app.description} ${categoryName(app.category)}`));
  const showFeature=!normalized&&category==='all'&&live;
  const submit=(event:FormEvent)=>{event.preventDefault();if(askText.trim())ask(askText.trim());};
  return <div className="market page-enter">
    <div className="market-head">
      <div className="eyebrow"><span className="tiny-line"/> AETHERHUB MARKETPLACE</div>
      <div className="page-heading"><div><h1>Agent 应用商店<span>.</span></h1><p>从实际工作出发，选择智能体与开源 AI 软件。支持免费演示和用自己的设备执行。</p></div>
      <div className="search"><Search size={18}/><input ref={search} placeholder="搜索应用或能力…" aria-label="搜索应用" value={query} onChange={e=>setFilter({...filter,query:e.target.value})}/>{query?<button className="icon-button" aria-label="清除搜索" onClick={()=>setFilter({...filter,query:''})}><X size={16}/></button>:<kbd><Command size={12}/> K</kbd>}</div></div>
    </div>
    {showFeature&&<section className="feature" aria-label="精选应用 LiveTalking">
      <div className="feature-info"><div className="feature-label"><span className="dot"/> 本期精选 <span className="label-slash">/</span> FEATURED 01</div><div className="feature-title"><h2>LiveTalking</h2><span>数字人直播间</span></div><p>编排你的台词，指挥数字人开口。真实音画仅由你自己的 NVIDIA CUDA 节点生成，不接入公开推流。</p>
        <div className="feature-tags"><span><AudioLines size={13}/> 实时语音</span><span><Clapperboard size={13}/> 独立工作台</span></div>
        <div className="feature-actions"><button className="button primary" disabled={!live} onClick={()=>live&&(isOwnGpuApp(live)&&ownedAvailable?launchOwned(live):open(live))}>{live&&isOwnGpuApp(live)&&ownedAvailable?'启动应用':'查看应用与体验方式'} <ArrowRight size={17}/></button><button className="button text-button" onClick={()=>open(live)}>应用详情 <ArrowRight size={15}/></button><button className="button text-button" onClick={()=>catalog.current?.scrollIntoView({behavior:'smooth'})}>浏览应用 <ArrowDown size={15}/></button></div>
      </div>
      <div className="feature-art"><span className="art-indicator"><span className="dot"/> LIVE SYSTEM / 01</span><div className="art-audio" aria-hidden>{[7,14,10,22,31,17,26,12,18,8,13,6,17,28,20,10,16,7].map((height,i)=><i key={i} style={{height}}/>)}</div></div>
    </section>}
    <section className="chat-market-entry" aria-label="进入 AI 对话"><div className="assistant-icon"><MessageCircle size={22}/></div><div><div className="eyebrow">INDEPENDENT WORKSPACE</div><h2>和 AI 聊一聊</h2><p>不用选择应用：直接提问、解释知识、继续追问，或打开过去的对话。</p></div><button type="button" className="button primary" onClick={openChat}>打开 AI 对话 <ArrowRight size={16}/></button></section>
    <section className="assistant-strip" aria-label="智能导购">
      <div className="assistant-lead"><div className="assistant-icon"><Sparkles size={22}/></div><div><h2>不知道选哪个？<span>智能导购</span></h2><p>只推荐已接入应用并预填配置，不会授权、启动或扣款。</p></div></div>
      <form className="assistant-form" onSubmit={submit}><input maxLength={400} aria-label="描述使用需求" placeholder="例如：为我的咖啡新品准备一场数字人试播" value={askText} onChange={e=>setAskText(e.target.value)}/><button className="icon-button ask-button" disabled={assistant.busy||!askText.trim()} type="submit" aria-label="获取应用推荐">{assistant.busy?<span className="spinner"/>:<ArrowRight size={19}/>}</button></form>
      {(assistant.error||assistant.result)&&<div className="assist-result" aria-live="polite">{assistant.error?<p className="error-text">{assistant.error}</p>:assistant.result&&<><div><strong>{apps.find(app=>app.id===assistant.result?.app_id)?.name || '为你找到应用'}</strong><p>{assistant.result.reason}</p></div><button className="button outline" onClick={()=>assistant.result&&choose(assistant.result)}>查看预填 <ArrowRight size={15}/></button></>}</div>}
    </section>
    <section className="node-market-entry" aria-label="下载和管理自有节点"><div><strong>用自己的设备运行</strong><p>查看 Windows 客户端、安装条件和配对方式。Linux 暂不开放下载。</p></div><button type="button" className="button outline" onClick={openNodes}><Box size={16}/> 自有节点 <ArrowRight size={15}/></button></section>
    <section className="catalog" ref={catalog}>
      <div className="catalog-head"><div><div className="eyebrow"><LayoutGrid size={13}/> APPLICATION CATALOG</div><h2>探索应用</h2></div><span className="catalog-count">{matches.length.toString().padStart(2,'0')} 个已接入</span></div>
      <div className="tabs" role="group" aria-label="应用分类">{categories.map(value=><button key={value} className={value===category?'active':''} aria-pressed={value===category} onClick={()=>setFilter({...filter,category:value})}>{value==='all'?'全部分类':categoryName(value)}</button>)}</div>
      {problem?<div className="empty"><p className="error-text">{problem}</p><button className="button outline" onClick={load}>重试应用目录</button></div>:matches.length?<div className="app-grid">{matches.map(app=>{
        const defaultUnit=app.minimum_budget_points===undefined?'cents':'points';
        const type=app.kind==='live'?'独立工作台':app.kind==='offline'?'离线工具':'标准表单';
        return <article className="app-card" key={app.id}><div className="app-card-top"><div className={`app-icon ${app.kind==='live'?'live':'copy'}`}>{app.kind==='live'?<AudioWaveform size={23}/>:<Braces size={23}/>}</div><span className="pill">{app.kind==='live'?<Clapperboard size={12}/>:<Cpu size={12}/>} {type}</span></div><h3>{app.name}</h3><p>{app.description}</p><div className="app-card-foot"><span>{isOwnGpuApp(app)?(ownedAvailable?'自有 GPU · 平台 0 点':'真实应用暂未开放'):app.kind==='live'?`${units(app.price_cents_per_minute,app.price_points_per_minute,defaultUnit)} / 分钟`:`${units(1,app.copy_fee_points??3,defaultUnit)} / 次`} · v{app.version}</span><div className="owned-actions"><button className="button outline small-button" aria-label={`查看${app.name}详情`} onClick={()=>open(app)}>查看详情 <ArrowRight size={14}/></button>{isOwnGpuApp(app)&&ownedAvailable&&<button className="button primary small-button" onClick={()=>launchOwned(app)}>启动应用 <ArrowRight size={14}/></button>}</div></div></article>;
      })}</div>:<div className="empty"><Box size={25}/><p>{loaded?'此条件下没有已接入应用。试试其他搜索词或分类。':'正在加载应用目录…'}</p></div>}
      {!!roadmap.length&&<section className="catalog-roadmap" aria-label="评估方向"><div className="catalog-head"><div><div className="eyebrow">CAPABILITY ROADMAP</div><h2>正在评估的方向</h2></div><span className="catalog-count">未上架 · 不可运行</span></div><div className="roadmap-grid">{roadmap.map(app=><article className="roadmap-card" key={app.id}><span className="eyebrow">{app.project}</span><h3>{app.name}</h3><p>{app.description}</p></article>)}</div></section>}
    </section>
    <div className="market-foot"><span><Bot size={15}/> AetherHub · 独立 Agent 应用市场</span><a href="https://github.com/lipku/LiveTalking" target="_blank" rel="noreferrer">LiveTalking 源码 <ExternalLink size={13}/></a></div>
  </div>;
}
