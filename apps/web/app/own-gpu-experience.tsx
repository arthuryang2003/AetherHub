'use client';

import {ArrowLeft,ArrowRight,AudioWaveform,Box,MonitorPlay,Shield} from 'lucide-react';
import {useState} from 'react';
import type {App} from './api-client';
import {appDetail} from './catalog';
import {appSessionTextBytes,ownMediaLimits,validAppSessionText} from './app-session-protocol';
import {ModelTextGenerator} from './model-run-selector';
type OwnGpuExperienceProps={app:App;available:boolean;signedIn?:boolean;back:()=>void;launch:(script?:string)=>void;preview:()=>void;nodes:()=>void;models?:()=>void;draft?:string;onDraftChange?:(value:string)=>void};
export function OwnGpuExperience(props:OwnGpuExperienceProps){
  return <OwnedLiveExperience key={`${props.app.id}:${props.signedIn?'signed-in':'guest'}`} {...props}/>;
}
function OwnedLiveExperience({app,back,launch,preview,nodes,models,available,signedIn=false,draft,onDraftChange}:OwnGpuExperienceProps){
  const detail=appDetail(app);
  const [script,setScript]=useState(draft??detail.sample.script),[topic,setTopic]=useState('');
  const updateScript=(value:string)=>{setScript(value);onDraftChange?.(value);};
  return <section className="app-experience page-enter" aria-label="LiveTalking 自有节点应用">
    <button className="back" onClick={back}><ArrowLeft size={16}/> 返回应用商店</button>
    <header className="experience-header experience-live"><div><div className="eyebrow"><span className="tiny-line"/> APPLICATION / LIVETALKING</div><div className="experience-title"><div className="app-icon live"><AudioWaveform size={24}/></div><h1>{app.name}</h1></div><p>把台词送给你自己的 NVIDIA CUDA 节点，边生成边播放原创数字人画面和合成语音。平台不提供或代租 GPU。</p><div className="feature-tags"><span>自有 GPU · 唯一真实路径</span><span>同源流媒体</span><span>平台 0 点</span></div></div></header>
    <div className="experience-info"><section className="panel"><h2>准备什么</h2><dl><dt>节点</dt><dd>使用经审核的 Node 0.2.0 安装路径，在本机配对、完成 CUDA 和普通话语音自检并保持在线。</dd><dt>台词</dt><dd>{detail.material}</dd></dl></section><section className="panel"><h2><Shield size={18}/> 隐私与权益</h2><dl><dt>发送范围</dt><dd>只有你提交的台词和必要控制消息发给选定节点。页面不采集摄像头或麦克风，不公开直播。</dd><dt>真实范围</dt><dd>原创 GPU 渲染形象与合成普通话；不是上游神经写实权重，也不以本地模拟替代失败。</dd></dl></section></div>
    {signedIn&&<div className="experience-info"><section className="panel"><h2>编辑播报台词</h2><label htmlFor="livestage-script">台词草稿</label><textarea id="livestage-script" rows={4} maxLength={16384} value={script} onChange={event=>updateScript(event.target.value)}/><p className={script&&!validAppSessionText(script)?'error-text':'muted'}>{Array.from(script).length}/{ownMediaLimits.textCodePoints} 字符 · {appSessionTextBytes(script)}/{ownMediaLimits.textBytes} 字节。播报前请整理为不含控制字符的单行文字。</p><p className="muted">台词可以手动编辑，无需模型或 GPU。草稿只临时保留，不写入存储；进入工作台后要点击「播报／再播」才发送给选定的节点。</p><label htmlFor="livestage-topic">给个人模型的台词主题（可选）</label><textarea id="livestage-topic" rows={3} maxLength={4000} value={topic} onChange={event=>setTopic(event.target.value)}/><p className="muted">只会向模型发送主题和台词格式要求，不会发送此处已编辑的台词。</p>{models&&<button type="button" className="button outline" onClick={models}>管理个人模型服务</button>}</section><ModelTextGenerator purpose="livetalking_text" title="使用个人模型生成台词" prompt={topic.trim()?`请根据以下主题起草单行中文播报台词，不超过 120 字和 600 字节。仅输出台词正文。\n主题：${topic.trim()}`:''} onUse={updateScript}/></div>}
    <div className="paths-heading"><div className="eyebrow">CHOOSE HOW TO START</div><h2>启动或先演示</h2></div>
    <div className="path-grid"><article className="panel path-card"><div className="path-top"><div className="app-icon live"><AudioWaveform size={21}/></div><span className="pill">需自有合格节点</span></div><h3>启动真实应用</h3><p>登录后查看自己的可用节点，明确分配后才建立会话。不扣点、不自动切换设备或转云。</p><button className="button primary" onClick={()=>launch(signedIn?script:undefined)} disabled={!available}>{available?'启动应用':'真实应用暂未开放'} <ArrowRight size={16}/></button></article><article className="panel path-card"><div className="path-top"><div className="app-icon"><Box size={21}/></div><span className="pill">Windows x64</span></div><h3>准备自有节点</h3><p>查看安装路径是否已发布，配对设备并确认 CUDA 与语音就绪。不可用时，不会创建订单或借用其他设备。</p><button className="button outline" onClick={nodes}>查看节点与安装条件 <ArrowRight size={16}/></button></article><article className="panel path-card"><div className="path-top"><div className="app-icon"><MonitorPlay size={21}/></div><span className="pill green-text">无需登录</span></div><h3>独立免费演示</h3><p>浏览器模拟形象与本机语音或字幕，不上传台词，不创建任务，也不使用 GPU。</p><button className="button outline" onClick={preview}>开始免费演示 <ArrowRight size={16}/></button></article></div>
  </section>;
}
