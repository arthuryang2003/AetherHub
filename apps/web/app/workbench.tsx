'use client';

import {Activity, ArrowLeft, ArrowRight, AudioWaveform, Check, CircleStop, ClipboardList, Cpu, FlaskConical, LockKeyhole, MonitorPlay, Save, Shield, Sparkles, Wallet, X} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import {api,App,body,errorText,esc,Instance,isFinal,LiveTrialStatus,Log,Mode,MODE_TEXT,newerRun,permissionText,Result,Run,Runtime,Session,STATUS_TEXT,stopRun,trialRun,units,watchTrial,when} from './api-client';
import {appDetail,isOwnGpuApp,LIVETALKING_INTRO} from './catalog';
import type {Experience} from './experience';
import {reconciliationText,RunOutput,RunProgress} from './run-display';
import {isModelMode} from './model-providers';
import {ModelTextGenerator} from './model-run-selector';
import {studioOrigin,useStudioAllowed} from './studio-origin';
import {watchSnapshots} from './snapshots';
import {LocalRehearsal} from './local-rehearsal';
import {FirstPartyLiveStream} from './first-party-live-stream';
import {canStartLiveTrial,liveTrialRequest} from './live-trial-policy';

export type Draft = {name:string;product:string;script:string};
const STUDIO_URL=studioOrigin;
const CHANNEL='aether-studio-v1';
type FrameState = {mode:'preview'|'demo'|'live';active:boolean;script:string;run_id?:string};

function Studio({state}:{state:FrameState}) {
  const frame=useRef<HTMLIFrameElement>(null);
  const current=useRef(state);
  current.current=state;
  const enabled=useStudioAllowed();
  const [ready,setReady]=useState(false);
  const [waiting,setWaiting]=useState(false);
  const send=()=>frame.current?.contentWindow?.postMessage({channel:CHANNEL,type:'state',...current.current},STUDIO_URL);
  useEffect(()=>{if(enabled){const timeout=setTimeout(()=>setWaiting(true),7000);return()=>clearTimeout(timeout);}},[enabled]);
  useEffect(()=>{if(ready)send();},[ready,state]);
  useEffect(()=>{
    if(!enabled)return;
    const onMessage=async(event:MessageEvent)=>{
      const source=frame.current?.contentWindow;
      if(event.origin!==STUDIO_URL||!source||event.source!==source||event.data?.channel!==CHANNEL)return;
      const message=event.data;
      if(message.type==='ready'){setReady(true);send();return;}
      if(message.type!=='request'||typeof message.id!=='string'||message.id.length>128)return;
      const reply=(ok:boolean,data?:unknown,error?:string)=>source.postMessage({channel:CHANNEL,type:'response',id:message.id,ok,data,error},STUDIO_URL);
      const live=current.current;
      if(live.mode!=='live'||!live.active||!live.run_id||message.run_id!==live.run_id){reply(false,undefined,'当前没有匹配的活动实时任务。');return;}
      let payload:unknown;
      if(message.action==='offer'&&message.payload?.type==='offer'&&typeof message.payload?.sdp==='string'&&message.payload.sdp.length>0&&message.payload.sdp.length<=300000){payload={type:'offer',sdp:message.payload.sdp};}
      else if(message.action==='speak'&&typeof message.payload?.text==='string'&&message.payload.text.trim()&&message.payload.text.length<=3000){payload={text:message.payload.text};}
      else if(message.action==='interrupt'){payload={};}
      else{reply(false,undefined,'该媒体命令或参数不受支持。');return;}
      try{const data=await api(`/runs/${esc(live.run_id)}/media/${message.action}`,body(payload));if(current.current.run_id!==live.run_id||!current.current.active){reply(false,undefined,'该任务已停止或切换。');return;}reply(true,data);}catch(error){reply(false,undefined,errorText(error));}
    };
    window.addEventListener('message',onMessage);
    return()=>window.removeEventListener('message',onMessage);
  },[enabled]);
  return <>{!enabled?<div className="studio-placeholder"><Shield size={30}/><p>{enabled===null?'正在核对工作室来源…':'当前入口未配置独立且安全的 Studio 来源。不会连接本机或降级到 HTTP。'}</p></div>:<><iframe ref={frame} src={STUDIO_URL} title="LiveTalking 独立数字人工作室" sandbox="allow-scripts allow-same-origin" allow="autoplay" referrerPolicy="no-referrer" onLoad={send}/>{!ready&&waiting&&<div className="frame-warning" role="status">工作室尚未响应，请检查独立 Studio 服务与来源配置。</div>}</>}</>;
}

const sampleOutputs:Record<string,string>={
  copywriter:'户外随行水杯｜为每一次出发补给。带上日常用水，从通勤到周末漫步；想了解尺寸、材质或清洗方式，请核对商品详情。',
  'csv-insights':'渠道销售额（示例）\n线上：252（2 条）\n门店：128（2 条）\n总计：380（4 条）',
  'knowledge-digest':'匹配段落：[第 1–2 行] 自签收日起一年内提供保修。申请时请准备订单编号与故障照片。',
};

export function FreePreview({app,back,useSample}:{app:App;back:()=>void;useSample?:()=>void}){
  const sample=appDetail(app).sample;
  const studioAllowed=useStudioAllowed();
  const live=app.kind==='live';
  return <section className="page-enter section-page"><button className="back" onClick={back}><ArrowLeft size={16}/> 返回应用详情</button><div className="eyebrow"><FlaskConical size={15}/> LOCAL PREVIEW</div><h1>{app.name}<span>.</span></h1><p>本地免费演示 · 示例输入与展示内容。不会创建任务、调用付费服务或冻结余额。</p><div className="panel demo-preview"><div className="panel-head"><h2>{app.kind==='live'?'浏览器数字人试播':'示例输入与产出'}</h2><span className="pill">无费用</span></div>{live?<>{isOwnGpuApp(app)?<LocalRehearsal example={sample.script}/>:studioAllowed===true?<><div className="frame-wrap"><Studio state={{mode:'preview',active:true,script:sample.script}}/></div><p className="muted">AI 生成模拟形象 · 系统语音 · 不公开推流。打断仅结束当前播报。</p></>:studioAllowed===false?<LocalRehearsal example={sample.script}/>:<p className="muted" role="status">正在检查工作室来源…</p>}</>:<div className="sample-grid"><div><strong>输入：{sample.product}</strong><pre>{sample.script}</pre></div><div><strong>示意结果（非实时生成）</strong><pre>{sampleOutputs[app.id]||'将业务目标和素材带入工作台，即可查看此应用实际生成的站内结果。'}</pre></div></div>}{useSample&&(!live||studioAllowed===true)&&<button className="button outline" onClick={useSample}>使用样例进入工作台 <ArrowRight size={16}/></button>}</div></section>;
}

export function Workbench({app,initial,instance:initialInstance,attachedRun,session,runtime,experience,back,touch,openLogs}:{app:App;initial:Draft;instance:Instance|null;attachedRun?:Run;session:Session;runtime:Runtime|null;experience?:Experience;back:()=>void;touch:()=>void;openLogs:(run:Run)=>void}) {
  const live=app.kind==='live';
  const offline=app.kind==='offline';
  const isCsv=app.id==='csv-insights';
  const isCopy=app.id==='copywriter';
  const studioAllowed=useStudioAllowed();
  const demoSession=session.demo;
  const [draft,setDraft]=useState(initial);
  const [instance,setInstance]=useState(initialInstance);
  const [run,setRun]=useState<Run|null>(attachedRun||null);
  const [logs,setLogs]=useState<Log[]>([]);
  const [preview,setPreview]=useState(Boolean(attachedRun)||experience==='formal'||experience==='live-trial'||Boolean(initial.product&&initial.script));
  const [confirm,setConfirm]=useState(false);
  const [authorized,setAuthorized]=useState(false);
  const explicitModel=experience==='hopsapi'||experience==='k1kn'?experience:null;
  const [budget,setBudget]=useState(session.unit==='points'?String(Math.max((live&&experience!=='formal')?3:app.minimum_budget_points||3,10)):'3.00');
  const [mode,setMode]=useState<Mode>(attachedRun?.mode||(live?(experience==='live-trial'?'live-trial':experience==='formal'?'live':'demo'):explicitModel||'copy'));
  const real=Boolean(runtime?.live_available)&&studioAllowed===true;
  const [busy,setBusy]=useState('');
  const [problem,setProblem]=useState('');
  const [notice,setNotice]=useState('');
  const [output,setOutput]=useState<Result|null>(null);
  const [online,setOnline]=useState(false);
  const [localStopped,setLocalStopped]=useState(false);
  const [stopping,setStopping]=useState(false);
  const key=useRef<{fingerprint:string;value:string}|null>(null);
  const jobLock=useRef(false);
  const trialStartedHere=useRef<string|null>(null);
  const touchRef=useRef(touch);touchRef.current=touch;
  const runId=run?.id;
  const status=run?.status;
  const runMode=run?.mode;
  const pending=Boolean(run&&!isFinal(run));
  const closedTrial=run?.mode==='live-trial'&&isFinal(run);
  const isPoints=session.unit==='points';
  const trialMode=mode==='live-trial';
  const trialView=trialMode||run?.mode==='live-trial';
  const trialReady=isPoints&&canStartLiveTrial(app.id,runtime);
  const amount=isPoints?Number(budget):Math.round(Number(budget)*100);
  const historicModelMode=isModelMode(mode);
  const minimum=mode==='demo'?((isPoints?app.platform_fee_points:app.platform_fee_cents)??2)+1:isPoints?(app.minimum_budget_points??3):3;
  const available=isPoints?session.available_points:session.available_cents;
  const validBudget=trialMode||(isPoints?/^\d+$/:/^\d+(?:\.\d{1,2})?$/).test(budget.trim())&&Number.isSafeInteger(amount)&&amount>=minimum&&amount<=10000&&available!==undefined&&amount<=available;
  // Historical supplier runs stay readable; their modes cannot launch new jobs here.
  const modeAvailable=live?(trialMode?trialReady:mode==='live'?real:mode==='demo'&&studioAllowed===true):mode==='copy';
  const permissionSnapshot=trialMode?liveTrialRequest.permissions:app.permissions.filter(permission=>permission!=='model');
  const fee=mode==='copy'?units(1,app.copy_fee_points??3,session.unit):units(app.platform_fee_cents,app.platform_fee_points,session.unit);
  const result=run?.result||output;

  useEffect(()=>{
    if(!runId||runMode==='live-trial')return;
    const controller=new AbortController();
    const read=()=>api<{items:Log[]}>(`/runs/${esc(runId)}/logs`,{signal:controller.signal}).then(result=>setLogs(result.items||[])).catch(()=>{});
    void read();
    return()=>controller.abort();
  },[runId,runMode,status]);
  useEffect(()=>{
    if(!run||!runId||!pending)return;
    if(runMode==='live-trial'){
      const disconnect=watchTrial(run,next=>setRun(current=>current?newerRun(current,next):current),setOnline);
      return()=>{disconnect();setOnline(false);};
    }
    const controller=new AbortController();
    const accept=(next:Run)=>{if(next.id!==runId||!(next.status in STATUS_TEXT)||controller.signal.aborted)return;setRun(current=>current?.id===runId&&Date.parse(current.updated_at)>Date.parse(next.updated_at)?current:next);};
    const refresh=()=>api<Run>(`/runs/${esc(runId)}`,{signal:controller.signal}).then(accept).catch(()=>{});
    const close=watchSnapshots(runId,{snapshot:data=>{try{accept(JSON.parse(data) as Run);}catch{/* ignore malformed event */}},online:setOnline,refresh});
    void refresh();
    return()=>{controller.abort();close();setOnline(false);};
  },[runId,runMode,pending]);
  useEffect(()=>{if(status)touchRef.current();},[status]);

  const configure=(next:Draft)=>{setDraft(next);setAuthorized(false);};
  const saveInstance=async()=>{
    const name=draft.name.trim();if(!name)throw new Error('请先为实例填写名称。');
    const config={product:draft.product.trim(),script:draft.script.trim()};
    const saved=instance?await api<Instance>(`/instances/${esc(instance.id)}`,body({name,config},'PATCH')):await api<Instance>('/instances',body({app_id:app.id,name,config}));
    setInstance(saved);return saved;
  };
  const action=async(label:string,fn:()=>Promise<void>)=>{if(jobLock.current)return;jobLock.current=true;setBusy(label);setProblem('');setNotice('');try{await fn();}catch(error){setProblem(errorText(error));}finally{jobLock.current=false;setBusy('');}};
  const start=()=>action('start',async()=>{
    if(!preview||!authorized||!confirm||!validBudget||pending||!modeAvailable)throw new Error('请先完成预览、权限确认和预算设置。');
    if(!live&&!draft.product.trim())throw new Error('请填写商品、任务名或问题。');
    if(offline&&!draft.script.trim())throw new Error('请粘贴需要处理的文本。');
    const saved=await saveInstance();
    const payload=trialMode?{instance_id:saved.id,...liveTrialRequest}:{instance_id:saved.id,...(isPoints?{budget_points:amount}:{budget_cents:amount}),permissions:permissionSnapshot,mode};
    const fingerprint=JSON.stringify(payload);
    if(!key.current||key.current.fingerprint!==fingerprint)key.current={fingerprint,value:crypto.randomUUID()};
    const options={...body(payload),headers:{'Idempotency-Key':key.current.value}};
    const response=trialMode?trialRun(await api<LiveTrialStatus>('/runs',options),saved.version):await api<Run>('/runs',options);
    if(trialMode&&response.mode==='live-trial')trialStartedHere.current=response.id;
    key.current=null;setLocalStopped(false);setRun(response);setLogs([]);setOutput(null);setConfirm(false);setAuthorized(false);touch();
  });
  const stop=async()=>{
    if(!run||isFinal(run)||stopping)return;
    setLocalStopped(true);setStopping(true);setProblem('');
    try{const stopped=await stopRun(run);setRun(current=>current?newerRun(current,stopped):current);touch();}
    catch(error){setProblem(errorText(error));}
    finally{setStopping(false);}
  };
  const generate=()=>action('script',async()=>{
    if(!draft.product.trim())throw new Error('请先填写商品或主题。');
    if(!live&&run?.status!=='RUNNING')throw new Error('请先启动文案任务。');
    const result=await api<{text:string;source:string}>('/assist/script',body({product:draft.product.trim(),prompt:draft.script.trim(),...(!live&&run?.status==='RUNNING'?{run_id:run.id}:{})}));
    if(result.source!=='template')throw new Error('未收到本地模板结果。');
    if(live)configure({...draft,script:result.text});else setOutput(result);
    if(run&&!live){const fresh=await api<Run>(`/runs/${esc(run.id)}`);setRun(fresh);touch();}
    setNotice('已收到本地模板生成内容。');
  });
  const frameState:FrameState = run&&pending&&(run.mode==='demo'||run.mode==='live')?{mode:run.mode,active:run.status==='RUNNING'&&!localStopped,script:draft.script,run_id:run.id}:run&&isFinal(run)?{mode:'preview',active:false,script:draft.script}:{mode:'preview',active:preview,script:draft.script.trim()||LIVETALKING_INTRO};

  return <div className="workbench page-enter">
    <button className="back" onClick={back}><ArrowLeft size={16}/> 返回应用详情</button>
    <div className="work-title"><div className={`app-icon ${live?'live':'copy'}`}>{live?<AudioWaveform size={24}/>:<Cpu size={24}/>}</div><div><div className="eyebrow">{live?'APPLICATION / LIVETALKING':offline?'APPLICATION / OFFLINE':'APPLICATION / COPYWRITER'} · V{run?.version||instance?.version||app.version}</div><h1>{live?'LiveTalking 工作台':app.name}</h1></div></div>
    <div className="run-bar" aria-label="平台费用与运行控制"><div className="run-stat"><span>运行状态</span><strong className={status==='RUNNING'?'green-text':''}><span className="status-dot"/>{run?STATUS_TEXT[run.status]:'未启动'}</strong></div><div className="run-stat"><span>{app.name} · 版本与权限</span><strong>{run?.mode==='live-trial'&&!run.version?'历史版本未记录':`v${run?.version||instance?.version||app.version}`} · {run?(run.permissions?.length||0):'—'} 项</strong></div><div className="run-stat"><span>服务端已耗 / 预算</span><strong>{run?units(run.spent_cents,run.spent_points,run.unit):'—'} / {run?units(run.budget_cents,run.budget_points,run.unit):'—'}</strong></div><div className="run-bar-end"><button aria-label="平台紧急停止" className="button danger" disabled={!pending||stopping} onClick={()=>void stop()}><CircleStop size={18}/> {stopping?'正在发送停止请求':'平台紧急停止'}</button></div></div>
    {run?.status==='RECONCILING'&&<div className="banner warning" role="status">{reconciliationText(run)}</div>}
    {run&&<RunProgress run={run} stale={pending&&!online}/>}
    {run&&<details className="run-rights"><summary>查看已授权限 · {run.id}</summary><p>{run.permissions?.length?run.permissions.map(permissionText).join('、'):'未授权额外能力'}。流程使用站内额度；非现金点数没有人民币折算。</p></details>}
    {run?.error&&<div className="banner error" role="status">{run.error}</div>}
    {problem&&<div className="banner error" role="alert">{problem}</div>}
    {notice&&<div className="banner success" role="status">{notice}</div>}
    <div className="work-grid">
      <section className="panel config-panel"><div className="panel-head"><div><div className="eyebrow">01 / INSTANCE</div><h2>配置实例</h2></div><span className="pill"><LockKeyhole size={12}/> 私有</span></div>
        <label>实例名称<input value={draft.name} placeholder="为此实例命名" maxLength={80} disabled={pending} onChange={e=>configure({...draft,name:e.target.value})}/></label>
        <label>{offline?isCsv?'任务标题':'检索问题':'商品或主题'}<input value={draft.product} placeholder={appDetail(app).sample.product} maxLength={offline?120:240} disabled={pending} onChange={e=>configure({...draft,product:e.target.value})}/></label>
        <label>{live?'直播台词':offline?isCsv?'源数据（CSV）':'源文档':'文案要求'}<textarea value={draft.script} maxLength={offline?8000:live?3000:1500} rows={6} disabled={pending} onChange={e=>configure({...draft,script:e.target.value})} placeholder={live?'输入试播台词，或使用本地模板生成。':appDetail(app).sample.script}/></label>
        <div className="config-actions">{!live&&<button className="button outline" disabled={!!busy||pending} onClick={()=>{configure(appDetail(app).sample);setPreview(true);}}>填入示例</button>}{live&&<button className="button outline" disabled={!!busy||pending} onClick={generate}><Sparkles size={15}/> 生成台词</button>}<button className="button outline" disabled={!!busy||pending} onClick={()=>void action('save',async()=>{await saveInstance();touch();setNotice('实例已保存到当前工作区。');})}><Save size={15}/> {busy==='save'?'保存中…':'保存实例'}</button></div>
      </section>
      <section className="panel preview-panel"><div className="panel-head"><div><div className="eyebrow">02 / PREVIEW</div><h2>{trialView?'第一方真实数字人试用':live?'数字人工作室':offline?'任务预览与结果':'文案预览与结果'}</h2></div><span className="pill"><FlaskConical size={13}/> {trialView?'非模拟 · 限额试用':run&&pending?MODE_TEXT[run.mode]:'免费预览'}</span></div>
        {trialView?<FirstPartyLiveStream key={run?.id??'new-trial'} runId={run?.mode==='live-trial'?run.id:undefined} runStatus={run?.mode==='live-trial'?run.status:undefined} active={run?.mode==='live-trial'&&['PENDING','PREPARING','RUNNING'].includes(run.status)&&!localStopped} resumeBlocked={Boolean(run?.mode==='live-trial'&&run.id!==trialStartedHere.current)} initialText={draft.script}/>:live&&(preview||run)?<div className="frame-wrap"><Studio state={frameState}/></div>:<div className={`preview-stage ${live?'is-live':''}`}><div className="preview-content">{live?<MonitorPlay size={32}/>:<ClipboardList size={32}/>}<h3>{preview?'准备好启动':'先预览，再授权'}</h3><p>{live?'本地模拟不会创建运行、冻结余额或连接外部直播平台。':preview?`目标：${draft.product.trim()||'尚未填写'} · ${offline?`${draft.script.length} 个正文字符`:`文案要求：${draft.script.trim()||'默认模板'}`}`:'预览当前任务输入，不调用模型、不创建任务。'}</p>{!preview&&<button className="button primary" onClick={()=>{setPreview(true);setProblem('');}}>{live?'开始免费试播':'免费预览配置'} <ArrowRight size={16}/></button>}</div></div>}
        <div className="preview-footer"><span><Shield size={14}/> {trialView?'AI 生成合成音视频 · 无商户点数费用 · 不公开推流':live?frameState.mode==='preview'?'模拟试播 · 不发生真实外部直播操作':'独立来源 · 不连接外部直播账号':'预览无费用 · 生成操作由任务归因'}</span>{run&&<span className={online?'green-text':''}><Activity size={14}/> {pending?(online?'实时连接':'等待状态连接'):'任务已结束'}</span>}</div>
        {app.id==='copywriter'&&demoSession&&!isPoints&&run?.status==='RUNNING'&&run.mode==='copy'&&<div className="copy-actions"><button className="button primary" disabled={!!busy} onClick={generate}><Sparkles size={16}/> {busy==='script'?'生成中…':'生成商品文案'}</button></div>}
        {!live&&result&&<RunOutput key={run?.id} result={result} runId={run?.id}/>}
      </section>
    </div>
    {isCopy&&<ModelTextGenerator purpose="copy" title="使用个人模型生成文案" prompt={draft.product.trim()?`商品或主题：${draft.product.trim()}\n文案要求：${draft.script.trim()||'请生成一段商品文案。'}`:''}/>}
    <section className="panel launch-panel"><div><div className="eyebrow">03 / START A RUN</div><h2>确认并运行</h2><p>{trialMode?'资格和资源必须由平台确认。仅明确授权才会创建一次真实试用，不冻结或扣除商户点数。':live?'模拟运行按站内演示账本记账；实时模式仅在服务端配置后可选。两者均不公开推流。':offline?'本地处理，不会联网或调用模型；结果保存在该任务记录。':'这里启动站内模板任务，不会调用外部模型。上方的可选个人模型生成不创建站内运行。'}</p></div><div className="launch-actions">{run&&<button className="button outline" onClick={()=>openLogs(run)}>查看运行详情</button>}{run&&isFinal(run)&&live&&!trialView&&<button className="button outline" onClick={()=>{setRun(null);setLogs([]);setPreview(true);setLocalStopped(false);}}>返回试播</button>}<button className="button primary" disabled={!preview||pending||closedTrial||!!busy} onClick={()=>{setConfirm(true);setAuthorized(false);}}>{pending?'当前任务尚未结算':closedTrial?'本次试用已结束':trialMode?'确认试用权限':'设置权限与预算'} <ArrowRight size={16}/></button></div></section>
    {logs.length>0&&<section className="panel log-panel"><h2>运行日志</h2>{logs.slice(-5).map((log,i)=><div className="log-row" key={`${log.at}-${i}`}><time>{when(log.at)}</time><span>{log.message}</span></div>)}</section>}
    {confirm&&<div className="modal-backdrop" onClick={()=>{if(!busy)setConfirm(false);}}><section className="modal" role="dialog" aria-modal="true" aria-labelledby="confirm-title" onClick={e=>e.stopPropagation()}><div className="modal-top"><div className="app-icon live"><Wallet size={24}/></div><button className="icon-button" aria-label="关闭确认" disabled={!!busy} onClick={()=>setConfirm(false)}><X size={20}/></button></div><h2 id="confirm-title">{trialMode?'真实试用权限':'权限与单次预算'}</h2><p>锁定 v{instance?.version||app.version}。{trialMode?'试用不冻结或扣除点数。连接后请及时播报。打断只停止本次语音，结束任务请使用平台紧急停止；释放以平台记录的执行器回执为准。':'确认后冻结本次额度；正常回收最多计至停止受理后 30 秒。未获释放确认时，平台会继续核对。'}</p>
      {live&&<label>运行模式<select value={mode} onChange={e=>{setMode(e.target.value as Mode);setAuthorized(false);}} disabled={!!busy}><option value="demo" disabled={studioAllowed!==true}>模拟运行（站内演示账本）</option><option value="live" disabled={!real}>实时 WebRTC{real?'':'（未配置）'}</option><option value="live-trial" disabled={!trialReady}>第一方真实限额试用{trialReady?'':'（未开放）'}</option></select></label>}
      {isCopy&&<><label>处理方式<select value={mode} onChange={e=>{if(e.target.value==='copy'){setMode('copy');setAuthorized(false);}}} disabled={!!busy}><option value="copy">本地模板（不调用外部模型）</option>{historicModelMode&&<option value={mode} disabled>{MODE_TEXT[mode]}（历史模式，不可重跑）</option>}</select></label></>}
      {!trialMode&&!historicModelMode&&<><label>单次预算上限（{isPoints?'点':'元'}）<input autoFocus type="text" inputMode="decimal" value={budget} maxLength={12} disabled={!!busy} onChange={e=>{setBudget(e.target.value);setAuthorized(false);}}/></label>
      <div className="budget-help"><span>可用额度 {units(session.available_cents,session.available_points,session.unit)}</span><span>{mode==='copy'?'成功任务费':'固定任务费'} {fee}</span></div>
      {!validBudget&&<p className="error-text">预算需至少 {units(minimum,minimum,session.unit)}，且不超过可用额度和 {isPoints?'10,000 点':'¥100.00'} 上限。</p>}</>}

      {!modeAvailable&&<p className="error-text" role="status">{historicModelMode?'历史模型模式不能重新启动。如果要新建本地模板任务，请手动选择本地模板。':'当前运行方式未配置，不能启动。请选择其他可用方式；系统不会自动切换。'}</p>}
      {!historicModelMode&&<div className="permissions"><strong>应用权限与费用</strong><p>{permissionSnapshot.length?permissionSnapshot.map(permissionText).join('、'):'无需额外权限'}</p><p>{trialMode?'工作台只接收音视频。播报时仅将你提交的台词发送给已授权的真实引擎，请不要使用个人信息或无权分享的资料。':live?mode==='demo'?'模拟运行不占用云端 GPU，不连接外部直播账户。':`实时按 ${units(app.price_cents_per_minute,app.price_points_per_minute,session.unit)} / 分钟计量，不连接外部直播账号。`:'使用站内额度，不请求外部模型或网站，不发生现金扣款。'}</p></div>}
      <label className="check-label"><input type="checkbox" checked={authorized} disabled={!!busy||!modeAvailable} onChange={e=>setAuthorized(e.target.checked)}/> {trialMode?'我同意媒体权限，并明确申请一次不扣点的真实限额试用。':'我同意所列权限、费率和本次预算上限。'}</label>
      {problem&&<p className="error-text" role="alert">{problem}</p>}
      <button className="button primary full" disabled={!authorized||!validBudget||!modeAvailable||!!busy} onClick={start}>{busy==='start'?'正在启动…':'确认并启动'} <Check size={17}/></button>
    </section></div>}
  </div>;
}
