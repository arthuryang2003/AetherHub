'use client';

import {Activity, ArrowLeft, ArrowRight, Boxes, CircleStop, Code2, FileClock, GitBranch, LayoutGrid, LogIn, LogOut, Menu, MessageCircle, Orbit, Shield, SlidersHorizontal, UserRound, Wallet, X} from 'lucide-react';
import {FormEvent,useCallback,useEffect,useRef,useState} from 'react';
import {Analysis,api,ApiError,App,bearerSession,body,Capabilities,errorText,esc,Instance,isFinal,Ledger,LiveTrialStatus,Log,loginSession,MODE_TEXT,newerRun,Provider,publicBearerMode,LegacyRecommendation,Run,Runtime,Session,STATUS_TEXT,stopRun,trialRun,units,watchTrial,when} from './api-client';
import {emailCookieMode} from './auth-mode';
import {V2Home} from './v2-home';
import {watchSnapshots} from './snapshots';
import {ChatWorkspace} from './chat-workspace';
import {AccountRegistration} from './invite-registration';
import {PointsWallet} from './points-wallet';
import {NodeWorkspace} from './node-workspace';
import {ModelServiceWorkspace} from './model-service-workspace';
import {OwnGpuExperience} from './own-gpu-experience';
import {OwnGpuWorkspace} from './own-gpu-workspace';
import type {AppSessionView} from './app-session-client';
import {Market,MarketFilter} from './market';
import {Draft,FreePreview,Workbench} from './workbench';
import {Account,PaymentChannels} from './account';
import {AppExperience,Experience} from './experience';
import {appDetail,isOwnGpuApp} from './catalog';
import {reconciliationText,RunOutput,RunProgress} from './run-display';

type Screen='models'|'nodes'|'chat'|'market'|'app'|'preview'|'instances'|'runs'|'ledger'|'account'|'developer'|'own-gpu'|'work';
const NAV=[{key:'market',name:'应用商店',icon:LayoutGrid},{key:'chat',name:'AI 对话',icon:MessageCircle},{key:'models',name:'模型服务管理',icon:SlidersHorizontal},{key:'nodes',name:'我的算力节点',icon:Boxes},{key:'instances',name:'我的实例',icon:Boxes},{key:'runs',name:'运行记录',icon:Activity},{key:'ledger',name:'钱包与账单',icon:Wallet},{key:'account',name:'账号与安全',icon:UserRound}] as const;
const cwdTitle={models:'模型服务管理',nodes:'我的算力节点',chat:'AI 对话',market:'应用商店',app:'应用详情',preview:'本地演示',account:'账号与安全',instances:'我的实例',runs:'运行记录',ledger:'费用账单',developer:'开发者中心','own-gpu':'自有 GPU 工作台',work:'应用工作台'};
const accounts=[{username:'merchant-a',password:'merchant-a-demo',name:'商户 A',initial:'A'},{username:'merchant-b',password:'merchant-b-demo',name:'商户 B',initial:'B'}];
type Selected={app:App;draft:Draft;instance:Instance|null;run?:Run;key:number;experience?:Experience};

function Login({dismiss,success,demo,registration,publicRegistration,openRegistration}:{dismiss:()=>void;success:(session:Session)=>void;demo:boolean;registration:boolean;publicRegistration:boolean;openRegistration:boolean}){
  const [username,setUsername]=useState('');const [password,setPassword]=useState('');const [busy,setBusy]=useState(false);const [error,setError]=useState('');
  const request=useRef<AbortController|null>(null);
  const [register,setRegister]=useState(openRegistration),[registerBusy,setRegisterBusy]=useState(false),[registered,setRegistered]=useState(false);
  useEffect(()=>()=>request.current?.abort(),[]);
  const submit=async(e:FormEvent)=>{e.preventDefault();if(request.current)return;const controller=new AbortController();request.current=controller;setBusy(true);setError('');try{success(await loginSession(username.trim(),password,controller.signal));}catch(problem){if(!controller.signal.aborted)setError(errorText(problem));}finally{request.current=null;setPassword('');setBusy(false);}};
  return <div className="modal-backdrop" onClick={()=>{if(!busy&&!registerBusy)dismiss();}}><section className="modal login-modal" role="dialog" aria-modal="true" aria-labelledby="login-title" onClick={e=>e.stopPropagation()}><div className="modal-top"><span className="brand-icon"><Orbit size={25}/></span><button aria-label="关闭账户窗口" className="icon-button" disabled={busy||registerBusy} onClick={dismiss}><X size={20}/></button></div><div className="eyebrow">AETHERHUB / WORKSPACE</div><h2 id="login-title">{register?(publicRegistration?'注册商户账户':'邀请注册'):'登录商户工作区'}</h2>{register?<AccountRegistration inviteEnabled={registration} selfSignup={publicRegistration} busyChanged={setRegisterBusy} back={()=>setRegister(false)} success={name=>{setUsername(name);setRegister(false);setRegistered(true);}}/>:<>{registered&&<p className="green-text" role="status">账户已创建。请输入新设置的密码登录。</p>}<p>{demo?'选择一个隔离演示账户，体验实例、运行与费用记录。':'使用你的商户账号登录；访客仍可浏览应用及本地演示。'}</p>{demo&&<div className="demo-choices">{accounts.map(account=><button key={account.username} type="button" className={`demo-choice ${account.username===username?'selected':''}`} onClick={()=>{setUsername(account.username);setPassword(account.password);setError('');}} disabled={busy}><span>{account.initial}</span>{account.name}<ArrowRight size={15}/></button>)}</div>}<form onSubmit={submit}><label>账号<input value={username} autoComplete="username" onChange={e=>setUsername(e.target.value)} required/></label><label>密码<input value={password} type="password" autoComplete="current-password" onChange={e=>setPassword(e.target.value)} required/></label>{error&&<p className="error-text" role="alert">{error}</p>}<button type="submit" className="button primary full" disabled={busy}>{busy?'正在登录…':'登录工作区'} <ArrowRight size={16}/></button></form>{(registration||publicRegistration)&&<button type="button" className="button outline full" disabled={busy} onClick={()=>{setPassword('');setError('');setRegistered(false);setRegister(true);}}>{publicRegistration?'创建账户':'有邀请码？注册账户'} <ArrowRight size={15}/></button>}<div className="modal-foot"><Shield size={14}/> {demo?'本地演示账号 · 不是生产账户':publicBearerMode?'会话仅保留在此页面 · 刷新页面需重新登录':'内部试用 · 短信和邮箱验证码未开放'}</div></>}</section></div>;
}

export default function Home() {
  return emailCookieMode ? <V2Home/> : <LegacyHome/>;
}

function LegacyHome(){
  const [screen,setScreen]=useState<Screen>('market');
  const [pairFirst,setPairFirst]=useState(false);
  useEffect(()=>{if(new URLSearchParams(window.location.search).get('node')==='pair'){setPairFirst(true);setScreen('nodes');}},[]);
  const [mobile,setMobile]=useState(false);
  const [session,setSession]=useState<Session|null>(null);
  const [login,setLogin]=useState(false);
  const [apps,setApps]=useState<App[]>([]);
  const [catalogLoaded,setCatalogLoaded]=useState(false);
  const [marketFilter,setMarketFilter]=useState<MarketFilter>({query:'',category:'all'});
  const [publicApp,setPublicApp]=useState<App|null>(null);
  const [gpuScript,setGpuScript]=useState('');
  const [gpuDetailDraft,setGpuDetailDraft]=useState<string|undefined>();
  const [liveReturn,setLiveReturn]=useState<{from:'app'|'own-gpu';target:'models'|'nodes';appId:string;generation:number}|null>(null);
  const [demoEnabled,setDemoEnabled]=useState(false);
  const [registerEnabled,setRegisterEnabled]=useState(false);
  const [publicRegisterEnabled,setPublicRegisterEnabled]=useState(false);
  const [ownedAvailable,setOwnedAvailable]=useState(!publicBearerMode);
  const [openRegistration,setOpenRegistration]=useState(false);
  const [authReady,setAuthReady]=useState(false);
  const [runtime,setRuntime]=useState<Runtime|null>(null);
  const [providers,setProviders]=useState<Provider[]>([]);
  const [providerError,setProviderError]=useState('');
  const [providerLoading,setProviderLoading]=useState(false);
  const [catalogError,setCatalogError]=useState('');
  const [runtimeError,setRuntimeError]=useState('');
  const [selected,setSelected]=useState<Selected|null>(null);
  const [instances,setInstances]=useState<Instance[]>([]);
  const [runs,setRuns]=useState<Run[]>([]);
  const [ledger,setLedger]=useState<Ledger[]>([]);
  const [walletUnavailable,setWalletUnavailable]=useState(false);
  const legacyLedger=walletUnavailable||session?.unit!=='points'||session.demo;
  const [listBusy,setListBusy]=useState(false);
  const [assistant,setAssistant]=useState<{busy:boolean;error:string;result:LegacyRecommendation|null}>({busy:false,error:'',result:null});
  const [repo,setRepo]=useState('');const [analysis,setAnalysis]=useState<Analysis|null>(null);const [analyzing,setAnalyzing]=useState(false);const [analysisError,setAnalysisError]=useState('');const [artifactTab,setArtifactTab]=useState<'agent_yaml'|'dockerfile'>('agent_yaml');
  const [detail,setDetail]=useState<Run|null>(null);const [detailOnline,setDetailOnline]=useState(false);const [logs,setLogs]=useState<Log[]>([]);const [detailError,setDetailError]=useState('');const [stopping,setStopping]=useState(false);
  const authPending=useRef<((s:Session)=>void)|null>(null);
  const serial=useRef(0);
  const gpuRecords=useRef<AppSessionView[]>([]);
  const lifecycle=useRef(0);
  const tenant=useRef<string|null>(null);
  const userState=(value:Session|null)=>{tenant.current=value?.tenant_id||null;setSession(value);};
  const load=useCallback(()=>{setCatalogError('');api<{items:App[]}>('/apps').then(result=>{setApps((result.items||[]).filter(app=>app.kind!=='live'||isOwnGpuApp(app)));setCatalogLoaded(true);}).catch(error=>setCatalogError(errorText(error)));},[]);
  const initializeAuth=useCallback(async()=>{
    const generation=lifecycle.current;
    try{
      const config=await api<Capabilities>('/capabilities');
      if(generation!==lifecycle.current)return false;
      if(publicBearerMode?(config.auth_mode!=='public-bearer'||config.demo_accounts_enabled||window.location.protocol!=='https:'):(config.auth_mode==='public-bearer'))throw new ApiError('主站与 Core 的会话或 HTTPS 配置不匹配；登录已禁用。',0);
      setDemoEnabled(!publicBearerMode&&config.demo_accounts_enabled);setRegisterEnabled(publicBearerMode&&config.registration_available===true);setPublicRegisterEnabled(publicBearerMode&&config.public_registration_available===true);setOwnedAvailable(!publicBearerMode||config.owned_gpu_available===true);setAuthReady(true);
      return true;
    } catch(error){if(generation===lifecycle.current){setAuthReady(false);setRegisterEnabled(false);setPublicRegisterEnabled(false);if(publicBearerMode)setOwnedAvailable(false);setRuntimeError(errorText(error));}return false;}
  },[]);
  useEffect(()=>{load();const generation=lifecycle.current;void initializeAuth().then(ready=>{if(!ready||publicBearerMode)return;api<Session>('/session').then(value=>{if(lifecycle.current===generation&&tenant.current===null)userState(value);}).catch(error=>{if(lifecycle.current===generation&&!(error instanceof ApiError&&error.status===401))setRuntimeError(errorText(error));});});},[load,initializeAuth]);
  const runtimeRead=useRef(0);
  const refreshRuntime=useCallback(async(signal?:AbortSignal)=>{const generation=lifecycle.current,serial=++runtimeRead.current;try{const value=await api<Runtime>('/runtime',{signal});if(lifecycle.current===generation&&runtimeRead.current===serial&&!signal?.aborted)setRuntime(value);}catch(error){if(!signal?.aborted)throw error;}},[]);
  useEffect(()=>{if(!session?.tenant_id)return;const controller=new AbortController();void refreshRuntime(controller.signal).catch(()=>{});return()=>controller.abort();},[session?.tenant_id,refreshRuntime]);
  const fetchProviders=useCallback(()=>{const generation=lifecycle.current;setProviderLoading(true);setProviderError('');api<{items:Provider[]}>('/payment/providers').then(result=>{if(generation===lifecycle.current)setProviders(result.items||[]);}).catch(error=>{if(generation===lifecycle.current)setProviderError(errorText(error));}).finally(()=>{if(generation===lifecycle.current)setProviderLoading(false);});},[]);
  useEffect(()=>{if(screen==='ledger'&&legacyLedger&&session?.tenant_id)fetchProviders();},[screen,legacyLedger,session?.tenant_id,fetchProviders]);
  const touch=useCallback(()=>{const current=lifecycle.current;api<Session>('/session').then(value=>{if(lifecycle.current===current&&tenant.current===value.tenant_id)userState(value);}).catch(()=>{});},[]);
  const requireUser=(callback:(s:Session)=>void)=>{if(session){callback(session);return;}const show=()=>{authPending.current=callback;setOpenRegistration(false);setRuntimeError('');setLogin(true);};if(authReady)show();else void initializeAuth().then(ready=>{if(ready)show();});};
  const showRegistration=()=>{if(!authReady||!publicRegisterEnabled||session)return;authPending.current=null;setOpenRegistration(true);setRuntimeError('');setLogin(true);};
  const move=(next:Screen)=>{setLiveReturn(null);if(next==='nodes')setPairFirst(false);setMobile(false);setRuntimeError('');setDetail(null);setScreen(next);window.scrollTo(0,0);};
  const nav=(next:Screen)=>next==='market'||next==='nodes'?move(next):requireUser(()=>move(next));
  const resetPrivate=()=>{gpuRecords.current=[];setGpuDetailDraft(undefined);setGpuScript('');setLiveReturn(null);setRuntime(null);setProviders([]);setProviderError('');setProviderLoading(false);setInstances([]);setRuns([]);setLedger([]);setWalletUnavailable(false);setSelected(null);setDetail(null);setLogs([]);setDetailError('');setAssistant({busy:false,error:'',result:null});setAnalysis(null);setRepo('');setAnalysisError('');setAnalyzing(false);setStopping(false);};
  const logout=async()=>{setRuntimeError('');try{await api<void>('/session',{method:'DELETE'});bearerSession.clear();lifecycle.current++;userState(null);resetPrivate();move('market');}catch(error){setRuntimeError(errorText(error));}};
  useEffect(()=>{
    if(!publicBearerMode)return;
    const unsub=bearerSession.watch(()=>{lifecycle.current++;authPending.current=null;userState(null);resetPrivate();setScreen('market');setLogin(false);setRuntimeError('会话已结束，请重新登录。');});
    const discard=(event:PageTransitionEvent)=>{if(event.persisted)bearerSession.invalidate();};
    window.addEventListener('pageshow',discard);
    return()=>{unsub();window.removeEventListener('pageshow',discard);};
  },[]);
  const loggedIn=(value:Session)=>{lifecycle.current++;resetPrivate();userState(value);setLogin(false);setRuntimeError('');const pending=authPending.current;authPending.current=null;pending?.(value);};
  const launchOwned=(app:App,prefill?:Draft)=>{const script=prefill?.script??appDetail(app).sample.script;setPublicApp(app);setGpuDetailDraft(script);setGpuScript(script);move('app');if(ownedAvailable)requireUser(()=>{setGpuDetailDraft(script);setGpuScript(script);move('own-gpu');});};
  const open=(app:App,instance:Instance|null=null,custom?:Draft,run?:Run,experience?:Experience)=>isOwnGpuApp(app)?launchOwned(app,custom):requireUser(()=>{setPublicApp(app);setSelected({app,instance,draft:custom||{name:instance?.name||`我的${app.name}`,product:instance?.config.product||'',script:instance?(instance.config.script||''):(app.kind==='live'?appDetail(app).sample.script:'')},run,experience,key:++serial.current});move('work');});
  const showApp=(app:App)=>{setGpuDetailDraft(undefined);setPublicApp(app);move('app');};
  const openLiveSettings=(target:'models'|'nodes',from:'app'|'own-gpu')=>{
    if(!publicApp||!isOwnGpuApp(publicApp)||(target==='models'&&!session))return;
    move(target);setLiveReturn({from,target,appId:publicApp.id,generation:lifecycle.current});
  };
  const liveBack=liveReturn&&liveReturn.generation===lifecycle.current&&liveReturn.target===screen&&liveReturn.appId===publicApp?.id?liveReturn.from:null;
  const pickExperience=(experience:Experience)=>{if(!publicApp)return;if(experience==='preview')move('preview');else open(publicApp,null,undefined,undefined,experience);};
  const copySample=()=>{if(publicApp&&!isOwnGpuApp(publicApp))open(publicApp,null,appDetail(publicApp).sample,undefined,'simulate');};
  const ask=(query:string)=>requireUser(()=>{const generation=lifecycle.current;setAssistant({busy:true,error:'',result:null});api<LegacyRecommendation>('/assist/recommend',body({query})).then(result=>{if(lifecycle.current===generation)setAssistant({busy:false,error:'',result});}).catch(error=>{if(lifecycle.current===generation)setAssistant({busy:false,error:errorText(error),result:null});});});
  const choose=(rec:LegacyRecommendation)=>{const app=apps.find(candidate=>candidate.id===rec.app_id);if(!app){setAssistant({busy:false,error:'推荐的应用已不在可用目录。',result:null});return;}open(app,null,rec.prefill);};
  const loadList=useCallback((next:Screen)=>{
    const generation=lifecycle.current;
    if(!['instances','runs','ledger'].includes(next))return;
    setListBusy(true);setRuntimeError('');
    const request=next==='instances'?api<{items:Instance[]}>('/instances').then(result=>{if(lifecycle.current===generation)setInstances(result.items||[]);}):next==='runs'?Promise.all([api<{items:Run[]}>('/runs'),publicBearerMode?api<{items:LiveTrialStatus[]}>('/live-trial').catch(error=>{if(lifecycle.current===generation&&!(error instanceof ApiError&&error.status===404))setRuntimeError('真实试用记录暂不可读取。');return {items:[]};}):{items:[]}]).then(([result,trials])=>{if(lifecycle.current===generation){const entries=[...(result.items||[]),...(trials.items||[]).map(view=>trialRun(view))];setRuns(entries.sort((a,b)=>Date.parse(b.created_at)-Date.parse(a.created_at)));}}):api<{items:Ledger[]}>('/ledger').then(result=>{if(lifecycle.current===generation)setLedger(result.items||[]);});
    request.catch(error=>{if(lifecycle.current===generation)setRuntimeError(errorText(error));}).finally(()=>{if(lifecycle.current===generation)setListBusy(false);});
  },[]);
  useEffect(()=>{if(session?.tenant_id&&(screen!=='ledger'||legacyLedger))loadList(screen);},[screen,legacyLedger,session?.tenant_id,loadList]);
  const submitRepo=async(e:FormEvent)=>{e.preventDefault();if(analyzing)return;const generation=lifecycle.current;setAnalyzing(true);setAnalysisError('');setAnalysis(null);try{const result=await api<Analysis>('/assist/analyze',body({repo_url:repo.trim()}));if(lifecycle.current===generation)setAnalysis(result);}catch(error){if(lifecycle.current===generation)setAnalysisError(errorText(error));}finally{if(lifecycle.current===generation)setAnalyzing(false);}};
  const showRun=(run:Run)=>{move('runs');setLogs([]);setDetailError('');setDetail(run);};
  const detailId=detail?.id;const detailStatus=detail?.status;const detailMode=detail?.mode;
  useEffect(()=>{if(!detailId||detailMode==='live-trial')return;const controller=new AbortController();api<{items:Log[]}>(`/runs/${esc(detailId)}/logs`,{signal:controller.signal}).then(result=>setLogs(result.items||[])).catch(error=>{if(!controller.signal.aborted)setDetailError(errorText(error));});return()=>controller.abort();},[detailId,detailMode,detailStatus]);
  useEffect(()=>{
    if(!detail||!detailId||isFinal(detail))return;
    const accept=(run:Run)=>{if(run.id!==detailId||!Object.hasOwn(STATUS_TEXT,run.status))return;setDetail(current=>current?.id===detailId?newerRun(current,run):current);setRuns(current=>current.map(entry=>entry.id===detailId?newerRun(entry,run):entry));};
    if(detailMode==='live-trial'){
      const disconnect=watchTrial(detail,accept,setDetailOnline);
      return()=>{disconnect();setDetailOnline(false);};
    }
    const controller=new AbortController();
    const refresh=()=>api<Run>(`/runs/${esc(detailId)}`,{signal:controller.signal}).then(run=>{if(!controller.signal.aborted)accept(run);}).catch(()=>{});
    const close=watchSnapshots(detailId,{snapshot:data=>{try{accept(JSON.parse(data) as Run);}catch{/* invalid event */}},online:setDetailOnline,refresh});
    void refresh();
    return()=>{close();controller.abort();setDetailOnline(false);};
  },[detailId,detailMode,detailStatus]);
  const stopFromHistory=async()=>{if(!detail||isFinal(detail)||stopping)return;const runId=detail.id;const generation=lifecycle.current;setStopping(true);setDetailError('');try{const result=await stopRun(detail);if(generation===lifecycle.current){setDetail(current=>current?.id===runId?newerRun(current,result):current);setRuns(current=>current.map(run=>run.id===runId?newerRun(run,result):run));touch();}}catch(error){if(generation===lifecycle.current)setDetailError(errorText(error));}finally{if(generation===lifecycle.current)setStopping(false);}};
  const resume=async(run:Run)=>{const app=apps.find(a=>a.id===run.app_id);if(!app){setDetailError('该应用已不在当前目录中。');return;}const generation=lifecycle.current;try{const instance=await api<Instance>(`/instances/${esc(run.instance_id)}`);if(generation===lifecycle.current)open(app,instance,undefined,run);}catch(error){if(generation===lifecycle.current)setDetailError(errorText(error));}};
  const loginDismiss=()=>{authPending.current=null;setLogin(false);};
  return <div className="shell">
    {mobile&&<button className="mobile-shade" aria-label="关闭导航" onClick={()=>setMobile(false)}/>}
    <aside className={`sidebar ${mobile?'mobile-open':''}`}><button className="brand" onClick={()=>move('market')} aria-label="AetherHub 应用商店"><span className="brand-icon"><Orbit size={24}/></span><div><strong>AetherHub</strong><small>商户工作区</small></div></button>
      <nav aria-label="工作区导航"><div className="nav-label">WORKSPACE</div>{NAV.map(({key,name,icon:Icon})=><button key={key} className={`nav-link ${screen===key||(key==='market'&&['app','preview','work','own-gpu'].includes(screen))?'active':''}`} onClick={()=>nav(key)} aria-current={screen===key?'page':undefined}><Icon size={18}/>{name}{(screen===key||(key==='market'&&['app','preview','work','own-gpu'].includes(screen)))&&<span className="nav-indicator"/>}</button>)}<div className="nav-label second">BUILD</div><button className={`nav-link ${screen==='developer'?'active':''}`} onClick={()=>nav('developer')}><Code2 size={18}/>开发者中心{screen==='developer'&&<span className="nav-indicator"/>}</button></nav>
      <div className="sidebar-foot"><div className="side-env"><span className="status-dot"/> {demoEnabled?'本地演示环境':publicBearerMode?'公网工作区':'内部试用环境'} <span>V.01</span></div>{session?<div className="profile"><span className="avatar">{session.tenant_id.endsWith('b')?'B':'A'}</span><div><strong>{session.display_name}</strong><small>{session.demo?'演示商户':'已登录商户'}</small></div><button className="icon-button" aria-label="退出登录或切换账号" onClick={()=>void logout()}><LogOut size={16}/></button></div>:<button className="profile guest" onClick={()=>requireUser(()=>{})}><span className="avatar">A</span><div><strong>访客工作区</strong><small>登录启用运行与账单</small></div><LogIn size={16}/></button>}</div>
    </aside>
    <main className="main"><header className="topbar"><div className="breadcrumbs"><button className="icon-button mobile-menu" aria-label="打开导航" onClick={()=>setMobile(true)}><Menu size={21}/></button><span>AetherHub</span><span className="slash">/</span><strong>{cwdTitle[screen]}</strong></div><div className="top-actions"><button type="button" className="icon-button top-fast-chat" aria-label="打开 AI 对话" title="AI 对话" aria-current={screen==='chat'?'page':undefined} onClick={()=>nav('chat')}><MessageCircle size={19}/></button><span className="top-environment"><span className="dot"/> {demoEnabled?'演示环境':publicBearerMode?'公网工作区':'内部试用'}</span>{session?<button className="button outline small-button" onClick={()=>move('ledger')}><Wallet size={15}/> 可用 {units(session.available_cents,session.available_points,session.unit)}</button>:<><button className="button outline small-button" onClick={()=>requireUser(()=>{})}><LogIn size={15}/> 登录</button>{publicRegisterEnabled&&<button type="button" className="button primary small-button" onClick={showRegistration}>注册</button>}</>}</div></header>
      <div className="main-content">
        {runtimeError&&<div className="banner error" role="alert">{runtimeError}</div>}
        {screen==='market'&&<Market apps={apps} loaded={catalogLoaded} problem={catalogError} load={load} open={showApp} launchOwned={launchOwned} ownedAvailable={ownedAvailable} openChat={()=>nav('chat')} openNodes={()=>nav('nodes')} ask={ask} assistant={assistant} choose={choose} filter={marketFilter} setFilter={setMarketFilter}/>}
        {liveBack&&<button type="button" className="back" onClick={()=>move(liveBack==='own-gpu'&&ownedAvailable&&session?'own-gpu':'app')}><ArrowLeft size={16}/> {liveBack==='own-gpu'?'返回 LiveTalking 工作台':'返回 LiveTalking 应用'}</button>}
        {screen==='nodes'&&<NodeWorkspace key={session?.tenant_id||'guest'} signedIn={!!session} signIn={()=>requireUser(()=>{})} showPairFirst={pairFirst} ownedGPUAvailable={ownedAvailable}/>}
        {screen==='models'&&session&&<ModelServiceWorkspace key={`${session.tenant_id}:${lifecycle.current}`}/>}
        {screen==='chat'&&session&&<ChatWorkspace key={`${session.tenant_id}:${lifecycle.current}`} session={session} touch={touch}/>}
        {screen==='app'&&publicApp&&(isOwnGpuApp(publicApp)?<OwnGpuExperience key={`${publicApp.id}:${lifecycle.current}`} app={publicApp} signedIn={!!session} available={ownedAvailable} draft={gpuDetailDraft} onDraftChange={setGpuDetailDraft} back={()=>move('market')} launch={script=>launchOwned(publicApp,script===undefined?undefined:{...appDetail(publicApp).sample,script})} preview={()=>move('preview')} nodes={()=>openLiveSettings('nodes','app')} models={session?()=>openLiveSettings('models','app'):undefined}/>:<AppExperience app={publicApp} runtime={runtime} refreshRuntime={session?()=>refreshRuntime():undefined} back={()=>move('market')} open={pickExperience} openModels={()=>nav('models')}/>)}
        {screen==='preview'&&publicApp&&<FreePreview key={publicApp.id} app={publicApp} back={()=>move('app')} useSample={isOwnGpuApp(publicApp)?undefined:copySample}/>}
        {screen==='work'&&selected&&session&&<Workbench key={selected.key} app={selected.app} initial={selected.draft} instance={selected.instance} attachedRun={selected.run} session={session} runtime={runtime} experience={selected.experience} back={()=>move('app')} touch={touch} openLogs={showRun}/>}
        {screen==='account'&&session&&<Account session={session} logout={()=>void logout()}/>}
        {screen==='own-gpu'&&ownedAvailable&&session&&publicApp&&isOwnGpuApp(publicApp)&&<OwnGpuWorkspace key={session.tenant_id} app={publicApp} initialScript={gpuScript} records={gpuRecords} back={()=>move('app')} nodes={()=>openLiveSettings('nodes','own-gpu')} models={()=>openLiveSettings('models','own-gpu')}/>}
        {screen==='instances'&&<section className="section-page page-enter"><div className="eyebrow"><Boxes size={15}/> SAVED INSTANCES</div><h1>我的实例<span>.</span></h1><p>继续编辑和运行保存在当前商户下的应用实例。</p><div className="panel table-panel"><div className="panel-head"><h2>实例列表</h2><button className="button outline small-button" onClick={()=>loadList('instances')}>刷新</button></div>{instances.length?<div className="table-scroll"><table><thead><tr><th>实例</th><th>应用</th><th>版本</th><th>更新时间</th><th>操作</th></tr></thead><tbody>{instances.map(instance=><tr key={instance.id}><td>{instance.name}</td><td>{apps.find(app=>app.id===instance.app_id)?.name||instance.app_id}</td><td>{instance.version}</td><td>{when(instance.updated_at)}</td><td><button className="button outline small-button" disabled={!apps.some(app=>app.id===instance.app_id)} onClick={()=>{const app=apps.find(entry=>entry.id===instance.app_id);if(app)open(app,instance);}}>打开 <ArrowRight size={13}/></button></td></tr>)}</tbody></table></div>:<div className="empty"><Boxes size={28}/><p>{listBusy?'正在获取实例…':'还没有保存的实例。'}</p><button className="button outline" onClick={()=>move('market')}>前往应用商店</button></div>}</div></section>}
        {screen==='runs'&&<section className="section-page page-enter"><div className="eyebrow"><Activity size={15}/> RUN HISTORY</div><h1>运行记录<span>.</span></h1><p>查看任务状态、实时费用与运行日志，或从这里紧急停止任务。</p><div className="panel table-panel"><div className="panel-head"><h2>任务列表</h2><button className="button outline small-button" onClick={()=>loadList('runs')}>刷新</button></div>{runs.length?<div className="table-scroll"><table><thead><tr><th>运行 ID</th><th>模式</th><th>状态</th><th>费用 / 预算</th><th>创建时间</th></tr></thead><tbody>{runs.map(run=><tr key={run.id}><td><button className="link-button" title={run.id} onClick={()=>{setLogs([]);setDetailError('');setDetail(run);}}>{run.id}</button></td><td>{MODE_TEXT[run.mode]}</td><td><span className={`pill ${run.status==='RUNNING'?'green-text':''}`}>{STATUS_TEXT[run.status]}</span></td><td>{units(run.spent_cents,run.spent_points,run.unit)} / {units(run.budget_cents,run.budget_points,run.unit)}</td><td>{when(run.created_at)}</td></tr>)}</tbody></table></div>:<div className="empty"><FileClock size={28}/><p>{listBusy?'正在获取运行记录…':'还没有运行记录。'}</p></div>}</div>
          {detail&&<section className="panel detail-panel"><div className="panel-head"><div><div className="eyebrow">RUN DETAIL</div><h2>{STATUS_TEXT[detail.status]} · {MODE_TEXT[detail.mode]}</h2><p className="muted break-all">{detail.id}</p></div><button className="icon-button" aria-label="关闭详情" onClick={()=>setDetail(null)}><X size={18}/></button></div><div className="detail-actions">{detail.mode!=='live-trial'&&<button className="button outline" onClick={()=>void resume(detail)}>打开工作台 <ArrowRight size={15}/></button>}<button className="button danger" disabled={isFinal(detail)||stopping} onClick={()=>void stopFromHistory()}><CircleStop size={17}/> {stopping?'正在停止…':'平台紧急停止'}</button></div>{detail.status==='RECONCILING'&&<p className="error-text" role="status">{reconciliationText(detail)}</p>}{detail.error&&<p className="error-text">{detail.error}</p>}{detailError&&<p className="error-text" role="alert">{detailError}</p>}<RunProgress run={detail} stale={!isFinal(detail)&&!detailOnline}/>{detail.result&&<RunOutput key={detail.id} result={detail.result} runId={detail.id}/>}{detail.mode==='live-trial'?<p className="muted">历史试用可查看状态和执行器回执，不重新播放媒体。</p>:<><h3>运行日志</h3>{logs.length?logs.map((log,i)=><div className="log-row" key={`${i}-${log.at}`}><time>{when(log.at)}</time><span>{log.message}</span></div>):<p className="muted">暂无日志条目。</p>}</>}</section>}
        </section>}
        {screen==='ledger'&&session&&!legacyLedger&&<PointsWallet touch={touch} registrationAvailable={registerEnabled} onUnavailable={()=>setWalletUnavailable(true)}/>}
        {screen==='ledger'&&legacyLedger&&<section className="section-page page-enter"><div className="eyebrow"><Wallet size={15}/> USAGE & BILLING</div><h1>费用账单<span>.</span></h1><p>费用归因到唯一任务。内部试用点数不对应实际充值金额、人民币或云厂商账单。</p><div className="balance-grid"><div className="panel balance"><span>可用额度</span><strong>{units(session?.available_cents,session?.available_points,session?.unit)}</strong></div><div className="panel balance"><span>账户余额</span><strong>{units(session?.balance_cents,session?.balance_points,session?.unit)}</strong></div><div className="panel balance"><span>已冻结额度</span><strong>{units((session?.balance_cents||0)-(session?.available_cents||0),session?.balance_points===undefined||session.available_points===undefined?undefined:session.balance_points-session.available_points,session?.unit)}</strong></div></div><div className="panel table-panel"><div className="panel-head"><h2>账本明细</h2><button className="button outline small-button" onClick={()=>{loadList('ledger');touch();fetchProviders();}}>刷新</button></div>{ledger.length?<div className="table-scroll"><table><thead><tr><th>运行 ID</th><th>变动类型</th><th>金额</th><th>入账时间</th></tr></thead><tbody>{ledger.map((entry,i)=><tr key={`${entry.run_id}-${entry.at}-${i}`}><td>{entry.run_id||'—'}</td><td><span className="pill">{{freeze:'冻结',charge:'扣费',release:'解冻',credit:'试用点数发放'}[entry.type]}</span></td><td>{units(entry.amount_cents,entry.amount_points,entry.unit)}</td><td>{when(entry.at)}</td></tr>)}</tbody></table></div>:<div className="empty"><Wallet size={28}/><p>{listBusy?'正在获取账本…':'还没有费用记录。'}</p></div>}</div><PaymentChannels providers={providers} loading={providerLoading} error={providerError}/></section>}
        {screen==='developer'&&<section className="section-page page-enter"><div className="eyebrow"><GitBranch size={15}/> DEVELOPER / ONBOARDING</div><h1>开发者中心<span>.</span></h1><p>只读分析公开 GitHub 仓库、查看合规风险，并生成接入配置草稿。</p><form className="panel developer-form" onSubmit={submitRepo}><div className="panel-head"><div><div className="eyebrow">01 / REPOSITORY</div><h2>分析 GitHub 仓库</h2></div><span className="pill"><Shield size={13}/> 不执行源码</span></div><label htmlFor="repo">GitHub 仓库地址</label><div className="repo-row"><input id="repo" type="url" value={repo} required maxLength={300} placeholder="https://github.com/owner/repository" onChange={e=>setRepo(e.target.value)}/><button className="button primary" disabled={analyzing} type="submit">{analyzing?'正在分析…':'分析仓库'} <ArrowRight size={15}/></button></div><p className="muted">不会修改业务源码、构建镜像、启动沙箱或发布应用。</p>{analysisError&&<p className="error-text" role="alert">{analysisError}</p>}</form>
          {analysis&&<div className="panel analysis-panel"><div className="panel-head"><div><div className="eyebrow">02 / ANALYSIS</div><h2>接入分析与配置草稿</h2></div><span className="pill">{analysis.status==='draft'?'仅草稿':analysis.status}</span></div><div className="analysis-facts"><span>许可 <strong>{analysis.license||'未识别'}</strong></span><span>许可检查 <strong>{analysis.allowed?'通过初检':'需复核'}</strong></span><span>同源检查 <strong>{analysis.duplicate?'来源重复':'未发现重复'}</strong></span></div>{(analysis.warnings||[]).length>0&&<ul className="warnings">{analysis.warnings.map((warning,i)=><li key={i}>{warning}</li>)}</ul>}<div className="tabs" role="group" aria-label="配置草稿类型"><button aria-pressed={artifactTab==='agent_yaml'} className={artifactTab==='agent_yaml'?'active':''} onClick={()=>setArtifactTab('agent_yaml')}>agent.yaml</button><button aria-pressed={artifactTab==='dockerfile'} className={artifactTab==='dockerfile'?'active':''} onClick={()=>setArtifactTab('dockerfile')}>Dockerfile</button></div><pre>{analysis[artifactTab]||'未生成此草稿。'}</pre></div>}
        </section>}
      </div>
    </main>
    {login&&<Login dismiss={loginDismiss} success={loggedIn} demo={demoEnabled} registration={registerEnabled} publicRegistration={publicRegisterEnabled} openRegistration={openRegistration}/>}
  </div>;
}
