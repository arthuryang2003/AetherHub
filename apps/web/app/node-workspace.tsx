'use client';

import {ArrowRight,Box,Check,Clock3,Copy,FileText,Image,Link2,RefreshCw,Shield,Unlink} from 'lucide-react';
import Link from 'next/link';
import {useCallback,useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import {ApiError,emailCookieMode,errorText,when} from './api-client';
import type {SessionPhase} from './cookie-session';
import {nodeApi} from './node-client';
import type {NodeCapabilities,NodePairPreview,NodeTask,PairedNode} from './node-client';
import {nodeActiveTask,nodeLiveTalkingReadiness,nodePngSource,nodeTaskCopy,nodeTaskKinds,nodeTextBytes,nodeTimestamp,nodeUserCode} from './node-policy';
import type {NodeTaskKind} from './node-policy';
import {V2DownloadCenter} from './v2-download';
import {windowsReleaseFor,windowsReleaseKey} from './windows-download-policy';
import {WindowsDownloadCard} from './windows-node-download';
import './node.css';

const SUMMARY_LIMIT=4000;
const platforms=['windows','linux'] as const;
const platformName={windows:'Windows',linux:'Linux',amd64:'x64'};
const stateText:Record<string,string>={online:'在线',offline:'离线',paused:'已暂停',revoked:'已解绑',expired:'凭证已到期'};
const taskText:Record<NodeTask['status'],string>={QUEUED:'等待节点领取',LEASED:'节点已领取',SUCCEEDED:'已返回结果',CANCELED:'已取消',EXPIRED:'已到期',RECONCILING:'待核对',FAILED:'失败'};
const definitive=(error:unknown)=>error instanceof ApiError&&error.status>=400&&error.status<500&&error.status!==408&&error.status!==499;
const gpuText:Record<ReturnType<typeof nodeLiveTalkingReadiness>,string>={
  'site-disabled':'本站未开放自有节点 LiveTalking，不代表设备或安装包已通过 GPU 验证。',
  'platform-disabled':'当前账号未开放此节点平台的 LiveTalking。',
  unavailable:'无法通过当前在线心跳核实 LiveTalking 状态。',
  unverified:'平台尚未核实当前设备状态，不能判断 LiveTalking 是否可用。',
  unreported:'节点未报告 LiveTalking 所需的 CUDA 和离线语音能力。',
  busy:'节点已报告 CUDA 与语音自检通过，但当前正忙。',
  reported:'节点已通过最近的在线心跳报告 CUDA 与语音自检通过；这不是实际媒体运行验收。',
};
const nodeTime=(value:unknown,fallback:string)=>{const timestamp=nodeTimestamp(value);return timestamp?when(timestamp):fallback;};
const nodeErrors:Record<string,string>={nodes_unavailable:'当前站点尚未开放自有节点。',node_device_limited:'节点配对请求过多，请稍后再核对。',invalid_node_metadata:'节点信息不符合配对要求。',invalid_task:'本次输入不符合固定任务要求。',task_idempotency_conflict:'已有不同的任务使用此编号，请核对历史。',node_task_unavailable:'节点当前不可用，或未支持所选任务。',node_task_busy:'该节点仍有任务在等待或执行。',node_task_history_full:'节点任务记录已达到上限。'};
const nodeError=(error:unknown)=>error instanceof ApiError&&error.code&&Object.hasOwn(nodeErrors,error.code)?nodeErrors[error.code]:errorText(error);
const remaining=(time:string)=>Number.isFinite(Date.parse(time))&&Date.parse(time)>Date.now();
const label=(kind:NodeTaskKind)=>nodeTaskCopy[kind]?.label||'固定诊断任务';
const getKeys=(tasks:NodeTask[])=>new Set(tasks.map(task=>task.id));

type PairCandidate={code:string;view:NodePairPreview};
type UnknownDispatch={node:string;kind:NodeTaskKind;before:Set<string>};
type Notice={level:'error'|'note';text:string};
function LocalTask({task,onCancel,blocked}:{task:NodeTask;onCancel:()=>void;blocked:boolean}){
  const image=task.status==='SUCCEEDED'&&task.kind==='cpu-render-v1'?nodePngSource(task.result?.png):null;
  const summary=task.status==='SUCCEEDED'&&task.kind==='cpu-summary-v1'&&typeof task.result?.summary==='string'&&nodeTextBytes(task.result.summary)<=1024?task.result.summary:null;
  return <article className="node-task"><div className="node-task-title"><strong>{label(task.kind)}</strong><span className="pill">{taskText[task.status]||'状态未知'}</span></div><p className="muted">任务 ID <code>{task.id}</code> · 提交 {when(task.created_at)} · 截止 {when(task.expires_at)}</p>
    {task.status==='RECONCILING'&&<p role="status">节点执行结果未确认。平台不会重发，也不会转给云端。</p>}
    {task.status==='SUCCEEDED'&&task.kind==='cpu-render-v1'&&(image?<figure><img alt="固定原创示例的节点返回画面" src={image} width={160} height={90}/><figcaption>节点返回的固定 PNG。不是 GPU 或实时直播验证。</figcaption></figure>:<p className="error-text">节点返回的 PNG 未通过显示校验。</p>)}
    {task.status==='SUCCEEDED'&&task.kind==='cpu-summary-v1'&&(summary?<pre>{summary}</pre>:<p className="error-text">节点未返回可显示的摘要。</p>)}
    {(task.status==='QUEUED'||task.status==='LEASED')&&<button type="button" className="button outline small-button" onClick={onCancel} disabled={blocked}>取消本地任务</button>}
  </article>;
}

type NodeWorkspaceProps={signedIn:boolean;signIn:()=>void;showPairFirst:boolean;ownedGPUAvailable?:boolean;sessionPhase?:SessionPhase;
  reportDevices?:(items:PairedNode[]|null)=>void; primarySettings?:React.ReactNode;recheckPrimary?:()=>void};
export function NodeWorkspace(props:NodeWorkspaceProps){
  return <NodeWorkspaceView key={props.signedIn?'member':'guest'} {...props}/>;
}

function NodeWorkspaceView({signedIn,signIn,showPairFirst,ownedGPUAvailable=false,sessionPhase,reportDevices,primarySettings,recheckPrimary}:NodeWorkspaceProps){
  const [downloadSecure,setDownloadSecure]=useState(false);
  useEffect(()=>setDownloadSecure(window.location.protocol==='https:'),[]);
  const [caps,setCaps]=useState<NodeCapabilities|null>(null),[devices,setDevices]=useState<PairedNode[]>([]),[selected,setSelected]=useState<string|null>(null),[taskRows,setTaskRows]=useState<NodeTask[]>([]);
  const [capabilityError,setCapabilityError]=useState(false);
  const [loading,setLoading]=useState(true),[readError,setReadError]=useState(''),[tasksError,setTasksError]=useState(''),[tasksLoading,setTasksLoading]=useState(false);
  const [code,setCode]=useState(''),[candidate,setCandidate]=useState<PairCandidate|null>(null),[confirmed,setConfirmed]=useState(false),[revoking,setRevoking]=useState<string|null>(null);
  const [pending,setPending]=useState(''),[notice,setNotice]=useState<Notice|null>(null),[kind,setKind]=useState<NodeTaskKind>('cpu-summary-v1'),[text,setText]=useState('');
  const [unknown,setUnknown]=useState<UnknownDispatch|null>(null),[cancelUnknown,setCancelUnknown]=useState<Set<string>>(new Set()),[unknownRevoke,setUnknownRevoke]=useState<Set<string>>(new Set());
  const [pairClock,setPairClock]=useState(()=>Date.now());
  const current=useRef(false),formLock=useRef(false),listSerial=useRef(0),taskSerial=useRef(0),selectedRef=useRef<string|null>(null);
  const pairPanel=useRef<HTMLElement>(null),pairField=useRef<HTMLInputElement>(null);

  const select=useCallback((id:string|null)=>{
    if(selectedRef.current===id)return;
    selectedRef.current=id;taskSerial.current++;setSelected(id);setTaskRows([]);setTasksError('');setTasksLoading(!!id);setText('');setRevoking(null);
  },[]);
  const refresh=useCallback(async(signal?:AbortSignal)=>{
    const serial=++listSerial.current;setLoading(true);
    const timeout=AbortSignal.timeout(12000);
    const requestSignal=signal?AbortSignal.any([signal,timeout]):timeout;
    let configRead=false;
    try{
      if(emailCookieMode&&!signedIn)return;
      const config:NodeCapabilities=signedIn?await nodeApi.capabilities(requestSignal):{pairing_available:false,tasks_available:false,downloads:(await nodeApi.downloads(requestSignal)).downloads};
      if(!current.current||signal?.aborted||serial!==listSerial.current)return;
      configRead=true;setCaps(config);setCapabilityError(false);
      if(!signedIn){setReadError('');return;}
      const {items}=await nodeApi.list(requestSignal);
      if(!Array.isArray(items))throw new Error('平台未返回有效的节点列表。');
      if(current.current&&!signal?.aborted&&serial===listSerial.current){setDevices(items);reportDevices?.(items);setReadError('');if(!items.some(node=>node.id===selectedRef.current))select(items[0]?.id||null);}
    }catch(error){if(current.current&&!signal?.aborted&&serial===listSerial.current){
      if(!configRead)setCapabilityError(true);
      reportDevices?.(null);
      if(signedIn&&error instanceof ApiError&&(error.status===401||error.status===403)){
        setCaps(null);setDevices([]);select(null);setCode('');setCandidate(null);setConfirmed(false);
      }
      setReadError(error instanceof ApiError&&error.status===404?'当前站点尚未部署节点服务。':`无法刷新节点状态：${errorText(error)}`);
    }}
    finally{if(current.current&&!signal?.aborted&&serial===listSerial.current)setLoading(false);}
  },[select,signedIn,reportDevices]);
  const readTasks=useCallback(async(id:string,signal?:AbortSignal)=>{
    const serial=++taskSerial.current;
    try{
      const value=await nodeApi.tasks(id,signal);
      if(!current.current||signal?.aborted||selectedRef.current!==id||taskSerial.current!==serial)return;
      setTaskRows(Array.isArray(value.items)?value.items:[]);setTasksError('');
    }catch(error){if(current.current&&!signal?.aborted&&selectedRef.current===id&&taskSerial.current===serial)setTasksError(`无法核对本地任务：${errorText(error)}`);}
    finally{if(current.current&&!signal?.aborted&&selectedRef.current===id&&taskSerial.current===serial)setTasksLoading(false);}
  },[]);
  useEffect(()=>{
    current.current=true;const request=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    let pending=false;
    const tick=async()=>{
      if(pending)return;
      pending=true;
      if(document.visibilityState==='visible'||!signedIn)await refresh(request.signal);
      pending=false;
      if(signedIn&&!request.signal.aborted)timer=setTimeout(()=>void tick(),12000);
    };
    const visible=()=>{if(document.visibilityState==='visible'){clearTimeout(timer);void tick();}};
    void tick();
    if(signedIn)document.addEventListener('visibilitychange',visible);
    return()=>{document.removeEventListener('visibilitychange',visible);current.current=false;request.abort();listSerial.current++;taskSerial.current++;clearTimeout(timer);};
  },[refresh,signedIn]);
  const activeDevice=devices.find(device=>device.id===selected);
  const online=!readError&&activeDevice?.status?.toLowerCase()==='online';
  useEffect(()=>{
    if(!signedIn||!selected||!online)return;const request=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    setTasksLoading(true);
    const tick=async()=>{if(document.visibilityState==='visible')await readTasks(selected,request.signal);if(!request.signal.aborted)timer=setTimeout(()=>void tick(),3500);};void tick();
    return()=>{request.abort();if(timer)clearTimeout(timer);};
  },[signedIn,selected,online,readTasks]);
  useEffect(()=>{if(showPairFirst&&signedIn){pairPanel.current?.scrollIntoView({block:'start'});pairField.current?.focus({preventScroll:true});}},[showPairFirst,signedIn,caps?.pairing_available]);
  useEffect(()=>{if(!candidate)return;const timer=setInterval(()=>setPairClock(Date.now()),1000);return()=>clearInterval(timer);},[candidate]);
  const similarTask=!!unknown&&unknown.node===selected&&taskRows.some(task=>task.kind===unknown.kind&&!unknown.before.has(task.id));
  const busy=activeDevice?.busy===true;
  const gpuState=activeDevice&&nodeLiveTalkingReadiness({siteAvailable:ownedGPUAvailable,snapshotVerified:!readError,
    platform:activeDevice.platform,allowedPlatforms:caps?.gpu_platforms,status:activeDevice.status,lastSeen:activeDevice.last_seen_at,
    capabilities:activeDevice.capabilities,busy:activeDevice.busy});
  const advertised=caps?.task_kinds;
  const kinds=online?nodeTaskKinds.filter(value=>activeDevice?.capabilities?.includes(value)&&(!advertised||advertised.includes(value))):[];
  const selectedKind=kinds.includes(kind)?kind:kinds[0];
  const bytes=nodeTextBytes(text);
  const taskOpen=taskRows.some(task=>nodeActiveTask(task.status));
  const canTask=!!selected&&!!selectedKind&&signedIn&&!!caps?.tasks_available&&online&&!readError&&!tasksError&&!tasksLoading&&!taskOpen&&!busy&&!pending&&(!unknown||unknown.node!==selected)&&(selectedKind!=='cpu-summary-v1'||bytes>0&&bytes<=SUMMARY_LIMIT);
  const codeValue=nodeUserCode(code);
  const pairOpen=!!caps?.pairing_available&&!readError&&signedIn;
  const remainingSeconds=candidate?Math.max(0,Math.ceil((Date.parse(candidate.view.expires_at)-pairClock)/1000)):0;

  function begin(operation:string){if(formLock.current)return false;formLock.current=true;setPending(operation);setNotice(null);return true;}
  function end(){if(current.current){formLock.current=false;setPending('');}}
  const clearPair=()=>{setCode('');setCandidate(null);setConfirmed(false);};
  const inspect=async(event:FormEvent)=>{
    event.preventDefault();if(!pairOpen||!codeValue||!begin('inspect'))return;
    try{
      const view=await nodeApi.inspect(codeValue);
      if(!current.current)return;
      if(typeof view?.name!=='string'||!platforms.includes(view.platform)||view.arch!=='amd64'||typeof view.version!=='string'||!remaining(view.expires_at))throw new Error('未找到有效的待配对节点。');
      setCandidate({code:codeValue,view});setConfirmed(false);setPairClock(Date.now());
    }catch(error){if(current.current){setCandidate(null);setConfirmed(false);setNotice({level:'error',text:error instanceof ApiError&&error.status===404?'此配对码不可用。请在自己的节点客户端核对原码和有效时间。':nodeError(error)});}}
    finally{end();}
  };
  const confirmPair=async(action:'approve'|'reject')=>{
    if(!pairOpen||!candidate||candidate.code!==codeValue||!remaining(candidate.view.expires_at)||action==='approve'&&!confirmed||!begin(action))return;
    try{
      if(action==='approve'){
        const result=await nodeApi.approve(candidate.code);
        if(result?.status!=='approved')throw new Error('未收到配对回执。');
        if(!current.current)return;
        setNotice({level:'note',text:'已批准。让节点客户端完成领取；节点实际在线后才可分配任务。'});
      }else{
        await nodeApi.cancelPair(candidate.code);if(!current.current)return;
        setNotice({level:'note',text:'已取消这次配对。'});
      }
      clearPair();void refresh();
    }catch(error){if(current.current){clearPair();setNotice({level:'error',text:definitive(error)?nodeError(error):'没有收到配对操作回执，不会重复提交。请先核对节点客户端和节点列表。'});void refresh();}}
    finally{end();}
  };
  const revoke=async()=>{
    if(!signedIn||readError||!revoking||activeDevice?.id!==revoking||activeDevice.status.toLowerCase()==='revoked'||unknownRevoke.has(revoking)||!begin('revoke'))return;
    const id=revoking;
    try{await nodeApi.revoke(id);if(current.current){recheckPrimary?.();setNotice({level:'note',text:'节点已解绑，旧凭证不能再领取任务。解绑不等于本机进程已退出，请在设备上核对。'});setRevoking(null);void refresh();void readTasks(id);}}
    catch(error){if(current.current){if(!definitive(error)){recheckPrimary?.();setUnknownRevoke(prior=>new Set([...prior,id]));}setNotice({level:'error',text:definitive(error)?nodeError(error):'解绑回执未确认。已停止重复提交，请刷新节点状态。'});setRevoking(null);void refresh();}}
    finally{end();}
  };
  const submitTask=async(event:FormEvent)=>{
    event.preventDefault();if(!canTask||!selected||!selectedKind)return;
    const key=globalThis.crypto?.randomUUID?.();if(!key){setNotice({level:'error',text:'当前页面无法生成安全请求编号；请使用受信任的站点入口。'});return;}
    if(!begin('task'))return;
    const id=selected,mode=selectedKind,before=getKeys(taskRows);
    try{
      const result=await nodeApi.enqueue(id,mode,key,text.trim());if(!current.current)return;
      if(!result?.id||result.node_id!==id||result.kind!==mode)throw new Error('节点任务回执无法匹配。');
      setTaskRows(rows=>[result,...rows.filter(task=>task.id!==result.id)]);setText('');
      setNotice({level:'note',text:'任务已入队。只有所选本机节点可以领取；不会回退到云端。'});void readTasks(id);
    }catch(error){if(current.current){if(!definitive(error))setUnknown({node:id,kind:mode,before});setNotice({level:'error',text:definitive(error)?nodeError(error):'没有收到可靠的提交回执。只核对任务历史，不会再次提交或改派。'});void readTasks(id);}}
    finally{end();}
  };
  const cancelTask=async(task:NodeTask)=>{
    if(!signedIn||readError||tasksError||!selected||task.node_id!==selected||cancelUnknown.has(task.id)||!begin('cancel'))return;
    try{await nodeApi.cancelTask(task.node_id,task.id);if(current.current){setNotice({level:'note',text:'已提交取消。若节点此前已领取，停机和结果仍须核对。'});void readTasks(task.node_id);}}
    catch(error){if(current.current){if(!definitive(error))setCancelUnknown(prior=>new Set([...prior,task.id]));setNotice({level:'error',text:definitive(error)?nodeError(error):'取消回执不明确，只查询状态，不会自动重发。'});void readTasks(task.node_id);}}
    finally{end();}
  };
  const release=windowsReleaseFor(downloadSecure?caps?.downloads:undefined,false,signedIn);
  const devicesFirst=emailCookieMode&&!showPairFirst&&devices.length>0;
  const legacyDownload=<section key="download" className="node-downloads" aria-labelledby="node-downloads-title"><div className="eyebrow">{showPairFirst?'GET THE CLIENT':'01 / DOWNLOAD'}</div><h2 id="node-downloads-title">下载节点</h2>
    {!showPairFirst&&<p>本站只面向 Windows 提供安装入口；Linux 尚未开放下载。下载和配对不等于 GPU 已就绪。</p>}
    <div className="node-download-grid"><WindowsDownloadCard key={release?windowsReleaseKey(release):'closed'} release={release} signedIn={signedIn} signIn={signIn}/></div></section>;
  const download=emailCookieMode ? <V2DownloadCenter key="download" phase={sessionPhase??(signedIn?'signed-in':'guest')} downloads={caps?.downloads}
    pending={loading&&!caps} error={capabilityError} retry={()=>void refresh()} signIn={signIn} inDevices/> : legacyDownload;

  const pairing=<section key="pairing" className="panel node-panel" ref={pairPanel} aria-labelledby="node-pair-title">{!emailCookieMode&&<div className="eyebrow">{showPairFirst?'01':'02'} / DEVICE PAIRING</div>}<h2 id="node-pair-title" tabIndex={-1}><Link2 size={20}/> 授权设备</h2><p>只输入你自己刚从节点客户端看到的短码。不要批准陌生人发给你的码；不需要粘贴密码、节点凭证或命令。</p>
        {!signedIn?<button type="button" className="button primary" onClick={signIn}>登录后授权 <ArrowRight size={16}/></button>:<><form className="node-pair-input" onSubmit={inspect}><label>设备配对码<input ref={pairField} placeholder="XXXXX-XXXXX" spellCheck={false} maxLength={11} autoCapitalize="characters" autoComplete="off" value={code} disabled={!pairOpen||!!pending} onChange={event=>{setCode(event.target.value);setCandidate(null);setConfirmed(false);}}/></label><button className="button primary" type="submit" disabled={!pairOpen||!codeValue||!!pending}>{pending==='inspect'?'正在查询…':'核对设备'}</button></form>{!pairOpen&&<p className="node-note" role="status">{loading?'正在检查配对资格…':'当前账号未开放节点配对。'}</p>}</>}
        {candidate&&<div className="node-confirm" aria-label="确认设备身份"><div className="node-card-heading"><div className="app-icon"><Box size={17}/></div><div><strong>{candidate.view.name}</strong><p>{platformName[candidate.view.platform]} {candidate.view.arch} · v{candidate.view.version.replace(/^v/,'')}</p></div></div><p className="muted"><Clock3 size={14}/> {remainingSeconds>0?`此码剩余约 ${remainingSeconds} 秒`:'此码已过期，请从节点客户端取得新码。'}</p><label className="check-label"><input type="checkbox" checked={confirmed} disabled={!!pending||!remainingSeconds} onChange={event=>setConfirmed(event.target.checked)}/> 这是我控制的设备。我同意将它绑定到当前账户，且只运行平台批准的本地任务。</label><div className="node-actions"><button type="button" className="button primary" disabled={!confirmed||!pairOpen||!!pending||!remainingSeconds} onClick={()=>void confirmPair('approve')}><Check size={15}/> 明确授权此节点</button><button type="button" className="button outline" disabled={!!pending||!remainingSeconds} onClick={()=>void confirmPair('reject')}>取消此次配对</button></div></div>}
      </section>;
  const manage=<section key="devices" className="panel node-panel" aria-labelledby="node-managed-title"><div className="node-heading"><div>{!emailCookieMode&&<div className="eyebrow">{showPairFirst?'02':'03'} / MY DEVICES</div>}<h2 id="node-managed-title">{emailCookieMode?'我的设备':'我的节点'}</h2></div><button type="button" className="button outline small-button" onClick={()=>{void refresh();if(selected&&online)void readTasks(selected);}} disabled={loading||!!pending}><RefreshCw size={14}/> 刷新</button></div>
      {readError&&<p className="error-text" role="alert">{readError}</p>}{!signedIn?<p className="muted">登录后才能查看、解绑或分配节点任务。</p>:devices.length?<ul className="node-list">{devices.map(device=><li key={device.id}><button type="button" className={`node-item ${device.id===selected?'active':''}`} onClick={()=>select(device.id)} disabled={!!pending} aria-current={selected===device.id?'page':undefined}><span><strong>{device.name}</strong><small>{platformName[device.platform]||device.platform} {device.arch} · v{device.version.replace(/^v/,'')}</small></span><span className={`pill ${!readError&&device.status.toLowerCase()==='online'?'green-text':''}`}>{readError?'待核对':stateText[device.status.toLowerCase()]||'未知'}</span></button></li>)}</ul>:<p className="muted">{loading?'正在读取节点…':readError?'节点列表尚未核实。':'当前账户没有已绑定节点。'}</p>}
      {activeDevice&&<section className="node-device-detail" aria-labelledby="node-detail-title">
         <h3 id="node-detail-title" className="node-details-title">设备状态</h3>
         <dl className="node-facts">
           <div><dt>最近心跳</dt><dd>{nodeTime(activeDevice.last_seen_at,'未收到有效记录')}</dd></div>
           <div><dt>凭证截止</dt><dd>{nodeTime(activeDevice.expires_at,'未核实')}</dd></div>
         </dl>
         {readError&&<p className="node-device-caption">这是上次读取的记录，不代表当前设备在线。</p>}
         {emailCookieMode && <p className="node-note"><strong>聊天存储</strong> · {activeDevice.platform!=='windows'?'主电脑存储适用于 Windows。':
           !online||!nodeTimestamp(activeDevice.last_seen_at)?'等待有效在线心跳。':activeDevice.capabilities?.includes('chat-history-v1')?
             '设备已报告聊天存储能力。主电脑绑定暂不可查询。':'设备尚未报告聊天存储能力。'}</p>}
         {gpuState&&<p className="node-note">{emailCookieMode&&<strong>GPU · </strong>}{gpuText[gpuState]}</p>}
         <p className="node-device-caption">{emailCookieMode?'如需暂停设备，请在本机客户端操作。':'网页不接收 CPU、内存、GPU 或存储的用量数据，无法显示遥测或核验设备配额。网页未开放重命名、指定默认设备、暂停或远程停止；如需停止设备，请在本机客户端操作。'}</p>
         {activeDevice.status.toLowerCase()!=='revoked'&&!unknownRevoke.has(activeDevice.id)&&<button type="button" className="button outline" disabled={!!pending||!!readError} onClick={()=>setRevoking(activeDevice.id)}><Unlink size={15}/> 解绑节点</button>}
         {unknownRevoke.has(activeDevice.id)&&activeDevice.status.toLowerCase()!=='revoked'&&<p className="node-note">解绑结果未核实，暂不重复提交。</p>}
       </section>}
      {revoking&&activeDevice?.id===revoking&&<div className="node-confirm"><p>解绑「{activeDevice.name}」将撤销旧节点凭证。已经开始的工作仍需核对，不会重新派发。</p><div className="node-actions"><button type="button" className="button danger" disabled={!!pending||!!readError} onClick={()=>void revoke()}>确认解绑</button><button type="button" className="button outline" disabled={!!pending} onClick={()=>setRevoking(null)}>返回</button></div></div>}
      </section>;
  const management=<div key="management" className="node-manage">{devicesFirst?[manage,pairing]:[pairing,manage]}</div>;
  const localTasks=signedIn&&<section id="local-tasks" className="panel node-panel node-task-panel" aria-labelledby="node-tasks-title"><div className="node-heading"><h2 id="node-tasks-title">本地 CPU 任务 · 文本摘要</h2><span className="pill">{activeDevice?`${activeDevice.name} · ${readError?'待核对':stateText[activeDevice.status.toLowerCase()]||'未知'}`:'尚未选择设备'}</span></div>
      <p>无需 CUDA 显卡。只分配给当前已配对且在线的本机节点，每台设备同时最多处理一个在途任务，不会回退到云端。</p>
      {tasksError&&<p className="error-text" role="alert">{tasksError}</p>}
      {!activeDevice?<p className="node-note">请先配对并保持本机 Windows 客户端在线，即可在此提交本地文本摘要任务。</p>:!caps?.tasks_available||!online||!kinds.length?<p className="node-note">{readError?'无法核实当前设备状态；暂不分配任务。':online?'当前节点还没有开放受支持的固定 CPU 任务（cpu-summary-v1 / cpu-render-v1）。':'节点不在线或已暂停；暂不能分配本机任务。'}</p>:<form onSubmit={submitTask}><div className="node-task-types" role="group" aria-label="选择固定本地任务">{kinds.map(value=>{const Icon=value==='cpu-render-v1'?Image:FileText;return <button key={value} type="button" aria-pressed={selectedKind===value} className="button outline" disabled={!!pending} onClick={()=>setKind(value)}><Icon size={15}/> {nodeTaskCopy[value].label}</button>;})}</div>{selectedKind&&<p>{nodeTaskCopy[selectedKind].help}</p>}
      {selectedKind==='cpu-summary-v1'&&<label>待提取摘要的正文<textarea rows={4} value={text} maxLength={SUMMARY_LIMIT} disabled={!!pending||unknown?.node===selected} onChange={event=>setText(event.target.value)} placeholder="粘贴经过授权的普通文本。请勿输入密码或私密信息。"/><small className={bytes>SUMMARY_LIMIT?'error-text':'muted'}>{bytes}/{SUMMARY_LIMIT} 字节</small></label>}
      {(taskOpen||busy)&&<p className="node-note">{taskOpen?'本节点有进行中或待核对的任务。平台不会重复派发。':'平台报告本节点仍有占用，请等待释放。'}</p>}
      {unknown?.node===selected&&<p className="node-note">{similarTask?'历史出现新的同类型任务，但无法确认是否来自本次提交；请核对，不要再次提交。':'上次提交仍待核对。请刷新，不要再次提交。'}</p>}
      <button className="button primary" type="submit" disabled={!canTask}>{pending==='task'?'正在确认…':'明确分配给此节点'} <ArrowRight size={15}/></button></form>}
      {activeDevice&&<div className="node-task-history"><h3>任务记录</h3>{tasksLoading?<p role="status">正在读取任务…</p>:!taskRows.length?<p className="muted">还没有本地任务。</p>:taskRows.map(task=><LocalTask key={task.id} task={task} onCancel={()=>void cancelTask(task)} blocked={!!pending||!!readError||!!tasksError||cancelUnknown.has(task.id)}/>)}</div>}
    </section>;

  return <section className={`node-workspace page-enter${emailCookieMode?' av-node-workspace':''}`} aria-label={emailCookieMode?'设备中心':'我的算力节点'}>
    {emailCookieMode?<header className="node-hero"><h1>{showPairFirst?'连接设备':'设备中心'}</h1></header>:
      <header className="node-hero"><div><div className="eyebrow"><Box size={16}/> AETHERHUB / LOCAL NODES</div><h1>我的算力节点<span>.</span></h1><p>将你控制的 Windows 或 Linux 设备连入工作区。浏览器批准设备，节点只向平台出站连接；固定任务由你确认，不开放远程终端。</p></div><span className="pill"><Shield size={14}/> 仅自有设备 · 不申请云算力</span></header>}
    {notice&&<p className={`banner ${notice.level==='error'?'error':'success'}`} role={notice.level==='error'?'alert':'status'}>{notice.text}</p>}
    {showPairFirst?management:emailCookieMode&&!signedIn?download:devicesFirst?<>{management}{localTasks}{primarySettings}{download}</>:<>{download}{primarySettings}{management}{localTasks}</>}
    {showPairFirst&&(emailCookieMode?<Link className="av-button" href="/download">查看 Windows 内测客户端</Link>:legacyDownload)}
  </section>;
}
