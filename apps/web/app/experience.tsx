'use client';

import {ArrowLeft,ArrowRight,AudioWaveform,Cpu,ExternalLink,FlaskConical,LockKeyhole,MonitorPlay,Radio,RefreshCw,Shield,Wallet} from 'lucide-react';
import {useState} from 'react';
import {App,Runtime,errorText,permissionText,publicBearerMode,units} from './api-client';
import {appDetail,categoryName,categoryOf} from './catalog';
import {modelFeePoints,modelMinimumBudget,modelOptions} from './model-providers';
import type {ModelMode} from './model-providers';
import {useStudioAllowed} from './studio-origin';
import {canStartLiveTrial} from './live-trial-policy';

export type Experience = 'preview'|'simulate'|'formal'|'live-trial'|ModelMode;

export function AppExperience({app,runtime,back,open,refreshRuntime,openModels}:{app:App;openModels?:()=>void;runtime:Runtime|null;back:()=>void;open:(experience:Experience)=>void;refreshRuntime?:()=>Promise<void>}){
  const [checking,setChecking]=useState(false),[capError,setCapError]=useState(''),[checked,setChecked]=useState(false);
  const refresh=async()=>{if(!refreshRuntime||checking)return;setChecking(true);setCapError('');setChecked(false);try{await refreshRuntime();setChecked(true);}catch(error){setCapError(errorText(error));}finally{setChecking(false);}};
  const live=app.kind==='live';
  const studioAllowed=useStudioAllowed();
  const liveReady=live&&studioAllowed===true&&runtime?.live_available;
  const trialReady=canStartLiveTrial(app.id,runtime);
  const options=!publicBearerMode&&app.id==='copywriter'?modelOptions(runtime):[];
  const registryPath=publicBearerMode&&app.id==='copywriter'&&openModels;
  const externalAvailable=options.some(opt=>opt.available);
  const data=appDetail(app);
  const unit=app.minimum_budget_points===undefined?'cents':'points';
  const minimum=units(3,app.minimum_budget_points,unit);
  const fee=live?units(app.platform_fee_cents,app.platform_fee_points,unit):units(1,app.copy_fee_points??3,unit);
  const minute=units(app.price_cents_per_minute,app.price_points_per_minute,unit);
  return <section className="app-experience page-enter">
    <button className="back" onClick={back}><ArrowLeft size={16}/> 返回应用商店</button>
    <header className={`experience-header ${live?'experience-live':''}`}>
      <div><div className="eyebrow"><span className="tiny-line"/> APPLICATION DETAILS · V{app.version}</div><div className="experience-title"><div className={`app-icon ${live?'live':'copy'}`}>{live?<AudioWaveform size={25}/>:<Cpu size={25}/>}</div><h1>{app.name}</h1></div><p>{app.description}</p><div className="feature-tags"><span>{categoryName(categoryOf(app))}</span><span>{live?'独立工作台':'标准表单'}</span><span>云端无需购买硬件</span></div></div>
    </header>
    <div className="experience-info"><section className="panel"><h2>准备与能力范围</h2><dl><dt>前置材料</dt><dd>{data.material}</dd><dt>不能做什么</dt><dd>{data.boundary}</dd>{data.source&&<><dt>开源来源</dt><dd><a className="inline-link" href={data.source} target="_blank" rel="noreferrer">LiveTalking <ExternalLink size={13}/></a> · {data.license}</dd></>}</dl></section>
    <section className="panel"><h2><Shield size={18}/> 数据权限与计费</h2><dl><dt>任务权限</dt><dd>{app.permissions.length?app.permissions.map(p=>p==='model'?'外部模型仅在显式选择时授权':permissionText(p)).join('、'):'不请求额外权限'}</dd><dt>费率与最低预算</dt><dd>{live?`实时 ${minute} / 分钟，固定费 ${fee}；`:`站内任务成功费 ${fee}，无外部消费；`}最低预算 {minimum}。</dd><dt>计费规则</dt><dd>仅运行确认后冻结；正常回收最多计至受理停止后 30 秒，释放未确认时显示待核对。</dd></dl></section></div>
    <div className="paths-heading"><div className="eyebrow">GET STARTED / 3 PATHS</div><h2>选择体验方式</h2></div>
    <div className="path-grid">
      <article className="panel path-card"><div className="path-top"><div className="app-icon"><MonitorPlay size={21}/></div><span className="pill green-text">现在可用</span></div><h3>本地免费演示</h3><p>{live?'浏览器模拟试播，使用示例形象与本机语音或字幕，不使用真实 GPU。':'使用内置样例浏览配置和产出示意。'} 无需登录、即开即用，不冻结、不扣点。</p><button className="button primary" onClick={()=>open('preview')}>开始免费演示 <ArrowRight size={16}/></button></article>
      <article className="panel path-card"><div className="path-top"><div className="app-icon trial"><FlaskConical size={21}/></div><span className="pill">{trialReady?'本账号可申请':'暂不可申请'}</span></div><h3>真实 GPU 限额试用</h3><p>{live?'通过工作台同源 HTTPS 接收实际合成语音和 GPU 渲染画面，不自动转付费。资格、执行器或链路未开放时，不能启动，也不会用模拟替代。':'本应用无需 GPU；不适用显卡试用。'}</p><p className="path-note">{trialReady?'试用不冻结或扣除商户点数，需单独确认媒体权限。':live?'真实媒体引擎、网络和试用资格尚未全部开放。':'不适用显卡试用。'}</p><button className="button outline" disabled={!trialReady} onClick={()=>open('live-trial')}>{trialReady?<Radio size={15}/>:<LockKeyhole size={15}/>} {trialReady?'配置真实试用':live?'试用未开放':'不适用'}</button>{live&&refreshRuntime&&<div className="trial-readiness"><button type="button" className={`button ${trialReady?'outline':'primary'}`} onClick={()=>void refresh()} disabled={checking} aria-describedby="trial-readiness-help"><RefreshCw size={15}/> {checking?'正在检查…':'刷新试用资格'}</button><small id="trial-readiness-help" role="status">{checked?(trialReady?'资格已更新，可在上方配置真实试用。':'刚刚核对：当前尚未开放。'):'管理员开启后，直接刷新资格；无需退出、重新登录或刷新整个页面。'}</small>{capError&&<p className="error-text" role="alert">{capError}</p>}</div>}</article>
      <article className="panel path-card"><div className="path-top"><div className="app-icon copy"><Wallet size={21}/></div><span className="pill">{live?liveReady?'外部引擎已配置':'实时工作室未开放':registryPath?'不发送上游请求':externalAvailable?'外部模型已配置':'真实付费未开放'}</span></div><h3>{registryPath?'模型服务配置':externalAvailable?'模型内部试用':liveReady?'真实引擎内部试用':'正式付费运行'}</h3><p>核对应用版本、权限和预算。关闭浏览器不等于停止。{options.length>0?` 外部推理需单独授权；成功使用 ${modelFeePoints} 个非现金试用点，最低预算 ${modelMinimumBudget} 点。不接受真实充值。`:''}</p>{liveReady&&<button className="button primary" onClick={()=>open('formal')}>前往实时工作台 <ArrowRight size={16}/></button>}{options.length>0&&<ul className="model-option-list" aria-label="外部模型服务">{options.map(option=><li key={option.mode}><strong>{option.label}</strong>{option.available?<button className="button outline small-button" onClick={()=>open(option.mode)}>配置模型 <ArrowRight size={14}/></button>:<span className="pill">未配置</span>}</li>)}</ul>}{registryPath&&<button className="button outline" onClick={openModels}>管理模型服务 <ArrowRight size={15}/></button>}{!registryPath&&!liveReady&&options.length===0&&<button className="button outline" disabled><LockKeyhole size={15}/> 真实付费未开放</button>}<button className="button text-button" disabled={live&&studioAllowed!==true} onClick={()=>open('simulate')}>体验{live?'站内模拟账本':'站内任务与账本'} <ArrowRight size={15}/></button></article>
    </div>
    {app.box_compatible&&<div className="banner future-banner"><strong>硬件盒子</strong><span>云端运行无需设备；正式接入后须确认设备归属、在线状态、版本兼容及数据权限。</span><button className="button outline" disabled>部署到硬件盒子（即将推出）</button></div>}
  </section>;
}
