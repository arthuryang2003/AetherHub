'use client';

import {ArrowLeft,ArrowRight,AudioWaveform,Box,CircleStop,RefreshCw,Shield} from 'lucide-react';
import {useCallback,useEffect,useRef,useState,type RefObject} from 'react';
import {ApiError,errorText,publicWorkspace,when} from './api-client';
import type {App} from './api-client';
import {appSessionApi} from './app-session-client';
import type {AppSessionView} from './app-session-client';
import {appSessionStates,appSessionTerminal} from './app-session-protocol';
import type {AppSessionState} from './app-session-protocol';
import {nodeApi} from './node-client';
import type {PairedNode} from './node-client';
import {OwnedMediaPlayer} from './owned-media-player';
import './owned-gpu.css';

const stateText:Record<AppSessionState,string>={PENDING:'等待节点领取',STARTING:'节点正在启动',READY:'节点已就绪',STOPPED:'平台已结束会话',FAILED:'会话未能继续'};
const releaseText:Record<AppSessionView['release'],string>={not_claimed:'节点未领取；没有可核对的 GPU 执行。',pending:'等待所选节点报告释放。',confirmed:'所选节点已报告本地执行资源释放。',unconfirmed:'没有收到节点释放回执；不能据此确认设备上的进程或 CUDA 资源已释放。'};
const rank:Record<AppSessionState,number>={PENDING:0,STARTING:1,READY:2,STOPPED:3,FAILED:3};
const releaseRank:Record<AppSessionView['release'],number>={not_claimed:0,pending:1,unconfirmed:2,confirmed:3};
const safe=(v:AppSessionView)=>v&&v.app_id==='livetalking'&&v.execution==='user_node'&&/^aps_[a-f0-9]{32}$/.test(v.id)&&typeof v.node_id==='string'&&appSessionStates.includes(v.status)&&Number.isSafeInteger(v.generation)&&v.generation>0&&Object.hasOwn(releaseText,v.release);
const gpuCapable=(node:PairedNode)=>node.capabilities?.includes('livetalking-cuda-v1')===true;
type GpuPlatform=PairedNode['platform'];
const eligible=(node:PairedNode,platforms:GpuPlatform[])=>platforms.includes(node.platform)&&node.status.toLowerCase()==='online'&&gpuCapable(node)&&!node.busy;
const nodeCondition=(node:PairedNode,platforms:GpuPlatform[])=>!platforms.includes(node.platform)?'该平台暂不支持真实应用':node.status.toLowerCase()==='revoked'?'已解绑':node.status.toLowerCase()==='expired'?'凭证已到期':node.status.toLowerCase()==='paused'?'节点已暂停':node.status.toLowerCase()!=='online'?'节点离线':!gpuCapable(node)?'未报告兼容的 CUDA 与语音能力':node.busy?'正在执行其他任务':'可执行 LiveTalking';
const uncertain=(e:unknown)=>!(e instanceof ApiError)||e.status===0||e.status>=500||e.status>=200&&e.status<300;
function newer(previous:AppSessionView,next:AppSessionView){
  if(previous.id!==next.id)return previous;
  if(appSessionTerminal(previous.status)&&!appSessionTerminal(next.status)||next.generation<previous.generation||rank[next.status]<rank[previous.status])return previous;
  if(appSessionTerminal(previous.status)&&appSessionTerminal(next.status)&&releaseRank[next.release]<releaseRank[previous.release])return previous;
  return next;
}

export function OwnGpuWorkspace({app,initialScript,records,back,nodes,models,reportDevices}:{app:App;initialScript:string;records:RefObject<AppSessionView[]>;back:()=>void;nodes:()=>void;models?:()=>void;
  reportDevices?:(items:PairedNode[]|null)=>void}){
  const [platforms,setPlatforms]=useState<GpuPlatform[]>([]);
  const [devices,setDevices]=useState<PairedNode[]>([]),[history,setHistory]=useState<AppSessionView[]>(()=>records.current),[session,setSession]=useState<AppSessionView|null>(null),[choice,setChoice]=useState('');
  const [confirmed,setConfirmed]=useState(false),[starting,setStarting]=useState(false),[stopping,setStopping]=useState(false),[localStop,setLocalStop]=useState(false),[createUnknown,setCreateUnknown]=useState(false);
  const [checking,setChecking]=useState(true),[nodesError,setNodesError]=useState(''),[sessionError,setSessionError]=useState(''),[problem,setProblem]=useState('');
  const alive=useRef(false),busy=useRef(false),fresh=useRef<string|null>(null),idRef=useRef<string|null>(null),readNodes=useRef(0),readSessions=useRef(0);
  const updateHistory=useCallback((merge:(rows:AppSessionView[])=>AppSessionView[])=>{const rows=merge(records.current).slice(0,32);records.current=rows;setHistory(rows);},[records]);
  const accept=useCallback((value:AppSessionView)=>{
    if(!alive.current||!safe(value))return;
    setSession(current=>current?.id===value.id?newer(current,value):current);
    updateHistory(rows=>rows.some(row=>row.id===value.id)?rows.map(row=>row.id===value.id?newer(row,value):row):[value,...rows]);
  },[updateHistory]);
  const show=useCallback((next:AppSessionView|null)=>{idRef.current=next?.id||null;setSession(next);setLocalStop(false);setProblem('');},[]);
  const refresh=useCallback(async(signal?:AbortSignal)=>{
    const deviceIndex=++readNodes.current,sessionIndex=++readSessions.current;
    const getDevices=Promise.all([nodeApi.list(signal),nodeApi.capabilities(signal)]).then(([value,caps])=>{
      if(alive.current&&!signal?.aborted&&deviceIndex===readNodes.current){setDevices(Array.isArray(value.items)?value.items:[]);reportDevices?.(Array.isArray(value.items)?value.items:null);setPlatforms(Array.isArray(caps.gpu_platforms)?caps.gpu_platforms.filter(platform=>platform==='windows'||platform==='linux'):(publicWorkspace?[]:['windows','linux']));setNodesError('');}
    }).catch(error=>{if(alive.current&&!signal?.aborted&&deviceIndex===readNodes.current){setNodesError(`暂时不能核对节点：${errorText(error)}`);reportDevices?.(null);}});
    const getSessions=appSessionApi.list(signal).then(result=>{
      if(!alive.current||signal?.aborted||sessionIndex!==readSessions.current)return;
      if(!Array.isArray(result?.sessions))throw new Error('平台返回了无效的会话列表。');
      const values=result.sessions.filter(safe);
      updateHistory(previous=>[...values.map(value=>{const prior=previous.find(entry=>entry.id===value.id);return prior?newer(prior,value):value;}),...previous.filter(entry=>!values.some(value=>value.id===entry.id))].slice(0,32));setSessionError('');
      if(!idRef.current){const open=values.find(value=>!appSessionTerminal(value.status)||value.release==='pending');if(open)show(open);}
      else{const updated=values.find(value=>value.id===idRef.current);if(updated)accept(updated);}
    }).catch(error=>{if(alive.current&&!signal?.aborted&&sessionIndex===readSessions.current)setSessionError(error instanceof ApiError&&error.status===404?'此站尚未开放自有 GPU 的运行会话。':'暂时无法核对会话列表。');});
    await Promise.all([getDevices,getSessions]);
    if(alive.current&&!signal?.aborted&&deviceIndex===readNodes.current)setChecking(false);
  },[accept,show,updateHistory,reportDevices]);
  useEffect(()=>{
    alive.current=true;const request=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    let pending=false;
    const tick=async()=>{
      if(pending)return;
      pending=true;
      if(document.visibilityState==='visible')await refresh(request.signal);
      pending=false;
      if(!request.signal.aborted)timer=setTimeout(()=>void tick(),10000);
    };
    const visible=()=>{if(document.visibilityState==='visible'){clearTimeout(timer);void tick();}};
    void tick();
    document.addEventListener('visibilitychange',visible);
    return()=>{document.removeEventListener('visibilitychange',visible);alive.current=false;request.abort();readNodes.current++;readSessions.current++;clearTimeout(timer);};
  },[refresh]);
  const sid=session?.id;
  const needsPoll=!!session&&(!appSessionTerminal(session.status)||session.release==='pending');
  const check=useCallback(async(id:string,signal?:AbortSignal)=>{
    try{const value=await appSessionApi.get(id,signal);if(!safe(value)||value.id!==id)throw new Error('平台返回不匹配的会话。');if(!signal?.aborted&&alive.current&&idRef.current===id){accept(value);setSessionError('');}}
    catch(error){if(!signal?.aborted&&alive.current&&idRef.current===id){setSessionError(error instanceof ApiError&&error.status===404?'当前平台找不到这条会话。不能由此推定本机资源已释放。':`未能核对会话：${errorText(error)}`);if(error instanceof ApiError&&[401,403,404].includes(error.status))setLocalStop(true);}}
  },[accept]);
  useEffect(()=>{
    if(!sid||!needsPoll)return;const request=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const tick=async()=>{await check(sid,request.signal);if(!request.signal.aborted)timer=setTimeout(()=>void tick(),1750);};void tick();
    return()=>{request.abort();if(timer)clearTimeout(timer);};
  },[sid,needsPoll,check]);

  const ready=devices.filter(device=>eligible(device,platforms)),selected=devices.find(item=>item.id===choice);
  const canStart=!starting&&!stopping&&!createUnknown&&!checking&&!nodesError&&!sessionError&&!session&&confirmed&&!!selected&&eligible(selected,platforms);
  const start=async()=>{
    if(!canStart||busy.current)return;
    const key=globalThis.crypto?.randomUUID?.();if(!key){setProblem('当前入口无法生成安全的会话编号，请使用受信任的站点。');return;}
    busy.current=true;setStarting(true);setProblem('');
    try{
      const response=await appSessionApi.create(key,choice);
      if(!alive.current)return;
      if(!safe(response)||choice&&response.node_id!==choice)throw new Error('会话回执与所选设备不匹配。');
      fresh.current=response.id;show(response);accept(response);setConfirmed(false);setCreateUnknown(false);
    }catch(error){if(alive.current){if(uncertain(error)){setCreateUnknown(true);setProblem('启动回执未确认。已停止进一步提交，请核对你自己的会话记录。');}else setProblem(errorText(error));void refresh();}}
    finally{if(alive.current){busy.current=false;setStarting(false);}}
  };
  const stop=async()=>{
    if(!session||appSessionTerminal(session.status)||busy.current)return;
    busy.current=true;setStopping(true);setLocalStop(true);setProblem('');
    const id=session.id;
    try{const stopView=await appSessionApi.stop(id);if(!safe(stopView)||stopView.id!==id)throw new Error('停止回执无效。');if(alive.current)accept(stopView);}
    catch(error){if(alive.current){setProblem(`本页音画已清除，但停止回执未确认：${errorText(error)}`);void check(id);}}
    finally{if(alive.current){busy.current=false;setStopping(false);}}
  };
  const node=devices.find(device=>device.id===session?.node_id);
  const manualRefresh=()=>{setChecking(true);void refresh();if(sid)void check(sid);};
  return <section className="own-gpu-workspace page-enter" aria-label="LiveTalking 自有 GPU 工作台">
    <button type="button" className="back" onClick={back}><ArrowLeft size={16}/> 返回应用详情</button>
    <header className="owned-hero"><div className="app-icon live"><AudioWaveform size={27}/></div><div><div className="eyebrow">OWNED COMPUTE / LIVETALKING</div><h1>{app.name}工作台<span>.</span></h1><p>真实生成仅使用你的节点，单次最长 10 分钟。没有云端租赁、试用转付费或模拟回退。</p></div></header>
    {problem&&<p role="alert" className="banner error">{problem}</p>}
    {nodesError&&<p role="alert" className="banner warning">{nodesError}</p>}{sessionError&&<p role="alert" className="banner warning">{sessionError}</p>}
    {session?<>
      <div className="panel owned-session-bar"><div><span>平台状态</span><strong>{stateText[session.status]}</strong></div><div><span>锁定节点</span><strong>{node?.name||session.node_id}</strong></div><div><span>费用</span><strong>0 商户点数</strong></div><button type="button" className="button danger" disabled={stopping||appSessionTerminal(session.status)} onClick={()=>void stop()}><CircleStop size={18}/> {stopping?'正在核对停止…':'平台紧急停止'}</button></div>
      <section className="panel owned-player"><div className="panel-head"><div><div className="eyebrow">OUTPUT / JPEG + PCM</div><h2>自有 GPU 音画</h2></div><span className="pill"><Shield size={13}/> 不采集麦克风／摄像头</span></div>
        <OwnedMediaPlayer key={session.id} session={session} canAttach={fresh.current===session.id} locallyStopped={localStop} initialScript={initialScript} onStatus={accept} onEnded={()=>void check(session.id)}/>
        <div className="owned-receipt" role="status"><strong>{releaseText[session.release]}</strong><span>停止播报、离开本工作台或收到停止状态，都不等于已确认 GPU 资源释放。</span></div>
        <div className="owned-actions"><button type="button" className="button outline" onClick={manualRefresh} disabled={checking}><RefreshCw size={15}/> 核对会话和设备</button>{appSessionTerminal(session.status)&&session.release!=='pending'&&<button type="button" className="button outline" onClick={()=>{fresh.current=null;show(null);setCreateUnknown(false);setConfirmed(false);void refresh();}}>返回节点选择</button>}</div>
      </section>
    </>:<div className="owned-select">
      <section className="panel owned-player"><div className="panel-head"><div><div className="eyebrow">01 / SELECT A NODE</div><h2>选择自有 GPU 节点</h2></div><button type="button" className="button outline small-button" disabled={checking} onClick={manualRefresh}><RefreshCw size={14}/> 刷新</button></div>
        <p className="muted">设备须已配对、在线、未暂停、空闲，并由节点报告实际 CUDA 与普通话语音自检通过。</p>
        {devices.length?<label>执行设备<select value={choice} disabled={starting} onChange={event=>{setChoice(event.target.value);setConfirmed(false);}}><option value="">请选择要使用的电脑</option>{devices.map(device=><option key={device.id} value={device.id} disabled={!eligible(device,platforms)}>{device.name} · {nodeCondition(device,platforms)}</option>)}</select></label>:<p role="status" className="owned-note">{checking?'正在核对节点…':'没有已配对的节点。如站点已发布经审核的安装路径，可下载、运行自检并授权自己的设备。'}</p>}
        {!!devices.length&&!ready.length&&<p className="owned-note">当前没有合格的在线空闲节点。请在设备上运行客户端，核对 CUDA 与语音能力；不会改用其他算力。</p>}
        {selected&&<p className="muted">{nodeCondition(selected,platforms)}{selected.last_seen_at?` · 最近心跳 ${when(selected.last_seen_at)}`:''}。指定设备不可用时不会改派。</p>}
        <button type="button" className="button outline" onClick={nodes}><Box size={16}/> 下载、配对或管理我的节点 <ArrowRight size={14}/></button>
      </section>
      <section className="panel owned-player"><div className="eyebrow">02 / CONFIRM AND LAUNCH</div><h2>确认启动应用</h2><p>只有明确启动才预留设备。建立会话后请点击「连接节点媒体」。你可以手写台词，也可以在本工作台选模型生成文字，再确认播报。只有点击播报才会把台词发给所选节点。</p>
      {models&&<button type="button" className="button outline small-button" disabled={starting} onClick={models}>先配置模型服务（可选）</button>}
      <label className="check-label"><input type="checkbox" checked={confirmed} disabled={starting||createUnknown} onChange={event=>setConfirmed(event.target.checked)}/> 我确认使用自己的节点，不使用云算力，并仅提交有权使用的台词。</label>
      {createUnknown&&<p className="owned-note" role="status">此前启动未确认。核对是否已有会话，不重复启动。<button type="button" className="button outline small-button" disabled={checking} onClick={manualRefresh}>核对会话</button></p>}
      <button type="button" className="button primary" disabled={!canStart} onClick={()=>void start()}>{starting?'正在申请节点…':'确认并启动应用'} <ArrowRight size={16}/></button></section>
    </div>}
    {!!history.length&&<section className="panel owned-player" aria-label="我的应用会话记录"><div className="eyebrow">MY APP SESSIONS</div><h2>最近会话</h2><p className="muted">可以核对状态和停止会话。本页保留近期状态；重新登录可找回进行中或待释放会话。不会存储或重连历史媒体。</p><div className="owned-history">{history.map(row=><button type="button" className="button outline" key={row.id} disabled={starting||stopping||!appSessionTerminal(session?.status||'STOPPED')&&session?.id!==row.id} onClick={()=>{if(sid!==row.id){fresh.current=null;show(row);}void check(row.id);}}>{stateText[row.status]} · {devices.find(entry=>entry.id===row.node_id)?.name||row.node_id.slice(0,12)} <ArrowRight size={14}/></button>)}</div></section>}
  </section>;
}
