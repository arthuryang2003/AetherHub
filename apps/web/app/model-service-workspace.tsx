'use client';

import {Activity,Check,Cloud,KeyRound,Link2,Plus,RefreshCw,Shield,SlidersHorizontal,Trash2,X} from 'lucide-react';
import {useCallback,useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import {ApiError,when} from './api-client';
import {ModelServiceInference} from './model-service-inference';
import {modelServiceApi} from './model-service-client';
import {canProbeModelService,formatMinorRate,modelPresetBases,readModelConnection,reviewedModelEndpoint,usableCustomBase} from './model-service-policy';
import type {ModelEntry,ModelEntryInput,ModelProviderKind,ModelScope,ModelService,ModelServiceInput,ModelServiceListing,ModelServicePatch,ModelUsageRecord,PlatformModelPricingInput} from './model-service-policy';
import './model-service.css';

const providerText:Record<ModelProviderKind,string>={openai:'OpenAI 官方',gemini:'Google Gemini 原生',hops:'HopsAPI',deepseek:'DeepSeek',k1kn:'K1KN','openai-compatible':'自定义 OpenAI 兼容服务'};
const creationKinds:ModelProviderKind[]=['openai','gemini','hops','deepseek','k1kn','openai-compatible'];
const errorLabel=(error:unknown)=>{
  if(!(error instanceof ApiError))return '未收到可信回执。请先刷新清单，不要重复提交。';
  if(error.code==='model_revision_conflict')return '配置已在别处更新。请核对最新版本，再决定是否保存。';
  if(error.code==='model_transport_unavailable')return '站点未开放上游连接。本次没有调用或切换模型。';
  if(error.status===404)return '此项已不存在，或当前账号没有访问权限。';
  if(error.status===401||error.status===403)return '当前会话没有此操作权限。';
  if(error.status===429)return '请求达到上限，请稍后手动核对。';
  if(error.status>=400&&error.status<500)return '无法完成操作。请核对输入、服务状态和配额。';
  return '未收到可信回执。请先刷新清单，不要重复提交。';
};

type EditorValue=ModelServiceInput|ModelServicePatch;
function ServiceEditor({service,locked,save,cancel}:{service?:ModelService;locked:boolean;save:(value:EditorValue)=>Promise<void>;cancel:()=>void}){
  const keyInput=useRef<HTMLInputElement>(null);
  const [name,setName]=useState(service?.name||''),[kind,setKind]=useState<ModelProviderKind>(service?.provider_kind||'openai');
  const [base,setBase]=useState(service?.provider_kind==='openai-compatible'?service.base_url:''),[enabled,setEnabled]=useState(service?.enabled??true),[invalid,setInvalid]=useState('');
  const endpointChanged=!!service&&(service.provider_kind!==kind||kind==='openai-compatible'&&service.base_url!==base);
  const submit=async(event:FormEvent)=>{
    event.preventDefault();if(locked)return;
    const api_key=keyInput.current?.value||'',label=name.trim();
    if(!label||kind==='openai-compatible'&&!usableCustomBase(base)){setInvalid('请填写服务名称和有效的 HTTPS Base URL，不含凭证、查询参数或片段。');return;}
    if((!service||endpointChanged)&&!api_key){setInvalid('新建服务或修改访问地址时，必须重新提供新的 API Key。');return;}
    if(api_key&&(/[^!-~]/u.test(api_key)||api_key.length<8||api_key.length>1024)){setInvalid('API Key 须为 8–1,024 个可打印 ASCII 字符，不含空白。');return;}
    setInvalid('');if(keyInput.current)keyInput.current.value='';
    const endpoint=kind==='openai-compatible'?{base_url:base}:{};
    if(service){await save({revision:service.revision,name:label,enabled,...(endpointChanged?{provider_kind:kind,...endpoint}:{}),...(api_key?{api_key}:{})});}
    else await save({name:label,provider_kind:kind,...endpoint,api_key,enabled});
  };
  const choices=service&&!creationKinds.includes(service.provider_kind)?[...creationKinds,service.provider_kind]:creationKinds;
  return <form className="panel model-form" onSubmit={event=>void submit(event)} aria-label={service?'编辑模型服务':'新增模型服务'}>
    <div className="panel-head"><div><div className="eyebrow">SERVICE CONFIGURATION</div><h2>{service?'编辑服务':'新增服务'}</h2></div><button type="button" className="icon-button" aria-label="关闭编辑" disabled={locked} onClick={cancel}><X size={17}/></button></div>
    <div className="model-form-fields"><label>服务名称<input value={name} onChange={e=>setName(e.target.value)} disabled={locked} required maxLength={64}/></label><label>服务商<select value={kind} onChange={e=>setKind(e.target.value as ModelProviderKind)} disabled={locked}>{choices.map(value=><option value={value} key={value}>{providerText[value]}</option>)}</select></label></div>
    {kind==='openai-compatible'?<label>HTTPS Base URL<input value={base} onChange={e=>setBase(e.target.value)} disabled={locked} maxLength={512} required placeholder="https://api.example.com/v1" autoComplete="off" type="url"/><small className="muted">自定义地址只保存到账号；不会向该地址发送 Key 或文字。不要在地址中包含凭证或查询参数。</small></label>:<p className="model-boundary">{providerText[kind]} Base URL：<code>{modelPresetBases[kind]}</code>（服务商预设）</p>}
    <label>API Key {(!service||endpointChanged)?'（必填）':'（留空保留；填写以替换）'}<input ref={keyInput} type="password" autoComplete="off" spellCheck={false} disabled={locked} maxLength={1024} required={!service||endpointChanged}/><small className="muted">按账号加密保存，不回显。日常调用或重新登录无需重填；更改端点或服务商须重新提供 Key。</small></label>
    <label className="model-check"><input type="checkbox" checked={enabled} disabled={locked} onChange={e=>setEnabled(e.target.checked)}/> 启用此配置</label>
    {invalid&&<p className="error-text" role="alert">{invalid}</p>}
    <button className="button primary" disabled={locked} type="submit"><Check size={16}/> 保存服务配置</button>
  </form>;
}
function ModelEditor({model,suggestedModel,locked,save,cancel}:{model?:ModelEntry;suggestedModel?:string;locked:boolean;save:(value:ModelEntryInput)=>Promise<void>;cancel:()=>void}){
  const [name,setName]=useState(model?.name||''),[upstream,setUpstream]=useState(model?.model||suggestedModel||''),[enabled,setEnabled]=useState(model?.enabled??true);
  const submit=(event:FormEvent)=>{event.preventDefault();if(locked||!name.trim()||!upstream.trim())return;void save({name:name.trim(),model:upstream.trim(),enabled});};
  return <form aria-label={model?'编辑模型':'添加模型'} className="model-inline-form" onSubmit={submit}>
    <div className="model-form-fields"><label>显示名称<input required value={name} maxLength={64} disabled={locked} onChange={e=>setName(e.target.value)}/></label><label>上游模型 ID<input autoComplete="off" spellCheck={false} value={upstream} required maxLength={128} disabled={locked} onChange={e=>setUpstream(e.target.value)}/></label></div>
    <label className="model-check"><input type="checkbox" checked={enabled} onChange={e=>setEnabled(e.target.checked)} disabled={locked}/> 启用此模型</label>
    <div className="model-actions"><button type="submit" className="button primary small-button" disabled={locked}>保存模型</button><button type="button" className="button outline small-button" disabled={locked} onClick={cancel}>取消</button></div>
  </form>;
}

function PricingEditor({model,revision,locked,save,cancel}:{model:ModelEntry;revision:number;locked:boolean;save:(value:PlatformModelPricingInput)=>Promise<void>;cancel:()=>void}){
  const [inputRate,setInputRate]=useState(String(model.pricing?.input_minor_per_1k??100));
  const [outputRate,setOutputRate]=useState(String(model.pricing?.output_minor_per_1k??300));
  const [reqLimit,setReqLimit]=useState(String(model.quota?.daily_request_limit??20));
  const [budgetMinor,setBudgetMinor]=useState(String(model.quota?.daily_budget_minor??2000));
  const [invalid,setInvalid]=useState('');
  const parseIntVal=(v:string)=>/^\d+$/.test(v.trim())?Number(v.trim()):NaN;
  const submit=(event:FormEvent)=>{
    event.preventDefault();if(locked)return;
    const input_minor_per_1k=parseIntVal(inputRate);
    const output_minor_per_1k=parseIntVal(outputRate);
    const daily_request_limit=parseIntVal(reqLimit);
    const daily_budget_minor=parseIntVal(budgetMinor);
    if(!Number.isSafeInteger(input_minor_per_1k)||!Number.isSafeInteger(output_minor_per_1k)||!Number.isSafeInteger(daily_request_limit)||!Number.isSafeInteger(daily_budget_minor)){
      setInvalid('单价（point_minor / 1K）与日限额须为非负整数（100 minor = 1.00 积分）。');return;
    }
    setInvalid('');
    void save({revision,input_minor_per_1k,output_minor_per_1k,daily_request_limit,daily_budget_minor});
  };
  return <form aria-label="配置平台模型定价与额度" className="model-inline-form" onSubmit={submit}>
    <div className="model-form-fields">
      <label>输入单价（minor / 1K Token）<input type="number" min={0} step={1} required value={inputRate} disabled={locked} onChange={e=>setInputRate(e.target.value)}/></label>
      <label>输出单价（minor / 1K Token）<input type="number" min={0} step={1} required value={outputRate} disabled={locked} onChange={e=>setOutputRate(e.target.value)}/></label>
      <label>每账号每日请求上限<input type="number" min={0} step={1} required value={reqLimit} disabled={locked} onChange={e=>setReqLimit(e.target.value)}/></label>
      <label>每账号每日预算上限（minor）<input type="number" min={0} step={1} required value={budgetMinor} disabled={locked} onChange={e=>setBudgetMinor(e.target.value)}/></label>
    </div>
    <small className="muted">100 minor = 1.00 积分。每次修改会产生不可变的新价格版本并递增服务修订。</small>
    {invalid&&<p className="error-text" role="alert">{invalid}</p>}
    <div className="model-actions"><button type="submit" className="button primary small-button" disabled={locked}>保存定价与额度</button><button type="button" className="button outline small-button" disabled={locked} onClick={cancel}>取消</button></div>
  </form>;
}

type Confirm={title:string;description:string;label:string;run:(signal:AbortSignal)=>Promise<unknown>;success:string;danger?:boolean};
type Notice={kind:'error'|'ok';text:string};
export function ModelServiceWorkspace(){
  const [scope,setScope]=useState<ModelScope>('personal'),[personal,setPersonal]=useState<ModelServiceListing|null>(null),[platform,setPlatform]=useState<ModelServiceListing|null>(null);
  const [chosen,setChosen]=useState<string|null>(null),[reading,setReading]=useState(true),[readError,setReadError]=useState('');
  const [candidateModel,setCandidateModel]=useState('');
  const [connection,setConnection]=useState<{id:string;revision:number;latency_ms:number;models:string[]}|null>(null);
  const [testModel,setTestModel]=useState<string|null>(null),[inferenceBusy,setInferenceBusy]=useState(false);
  const [busy,setBusy]=useState(false),[editor,setEditor]=useState<'new'|'edit'|null>(null),[modelEditor,setModelEditor]=useState<string|null>(null),[pricingEditor,setPricingEditor]=useState<string|null>(null);
  const [notice,setNotice]=useState<Notice|null>(null),[confirmation,setConfirmation]=useState<Confirm|null>(null),[usage,setUsage]=useState<{id:string;revision:number;entries:ModelUsageRecord[]}|null>(null);
  const alive=useRef(false),serial=useRef(0),locked=useRef<AbortController|null>(null);
  const refresh=useCallback(async(section:ModelScope,signal?:AbortSignal)=>{
    const seq=++serial.current;setReading(true);setReadError('');
    try{
      const result=await modelServiceApi.list(section,signal);
      if(!alive.current||signal?.aborted||seq!==serial.current)return;
      if(section==='personal')setPersonal(result);else setPlatform(result);
      setChosen(current=>current&&result.items.some(item=>item.id===current)?current:result.items[0]?.id||null);
    }catch(error){
      if(!alive.current||signal?.aborted||seq!==serial.current)return;
      if(section==='personal')setPersonal(null);else setPlatform(null);
      setReadError(error instanceof ApiError&&error.status===404?'此站尚未开放模型服务管理。没有配置或发送上游请求。':'暂时无法核对模型服务。请刷新，勿根据旧清单提交。');
    }finally{if(alive.current&&!signal?.aborted&&seq===serial.current)setReading(false);}
  },[]);
  useEffect(()=>{alive.current=true;return()=>{alive.current=false;serial.current++;locked.current?.abort();};},[]);
  useEffect(()=>{const operation=new AbortController();void refresh(scope,operation.signal);return()=>operation.abort();},[scope,refresh]);
  const listing=scope==='personal'?personal:platform;
  const service=listing?.items.find(item=>item.id===chosen);
  const writable=!!listing?.available&&!reading&&!busy&&!inferenceBusy&&!readError;
  const canInfer=scope==='personal'&&!!listing?.available&&listing.inference_available===true;
  const testing=service?.models.find(item=>item.id===testModel);
  const clearEditor=()=>{setEditor(null);setModelEditor(null);setPricingEditor(null);setUsage(null);setConnection(null);setCandidateModel('');setTestModel(null);};
  const view=(next:ModelScope)=>{if(busy||inferenceBusy||scope===next)return;clearEditor();setNotice(null);setConfirmation(null);setChosen(null);setReading(true);setReadError('');setScope(next);};
  const mutate=async(run:(signal:AbortSignal)=>Promise<unknown>,success:string,after?:()=>void,readBack=true)=>{
    if(!writable||locked.current)return;
    const op=new AbortController();locked.current=op;setBusy(true);setNotice(null);
    try{
      await run(op.signal);
      if(!alive.current||op.signal.aborted)return;
      setNotice({kind:'ok',text:success});after?.();if(readBack)await refresh(scope,op.signal);
    }catch(error){
      if(!alive.current||op.signal.aborted)return;
      setNotice({kind:'error',text:errorLabel(error)});if(readBack||error instanceof ApiError&&error.code==='model_revision_conflict')await refresh(scope,op.signal);
    }finally{if(locked.current===op)locked.current=null;if(alive.current&&!op.signal.aborted)setBusy(false);}
  };
  const saveService=async(value:EditorValue)=>{
    if(editor==='new'&&'api_key' in value&&typeof value.api_key==='string'&&'provider_kind' in value){await mutate(signal=>modelServiceApi.create(scope,value as ModelServiceInput,signal),'服务已保存。配置存在不等于已验证可连通。',clearEditor);}
    else if(service&&'revision' in value){await mutate(signal=>modelServiceApi.patch(scope,service.id,value,signal),'服务配置已更新。',clearEditor);}
  };
  const saveModel=async(input:ModelEntryInput)=>{
    if(!service||!modelEditor)return;
    const value={...input,revision:service.revision};
    await mutate(signal=>modelEditor==='new'?modelServiceApi.createModel(scope,service.id,value,signal):modelServiceApi.patchModel(scope,service.id,modelEditor,value,signal),'模型配置已保存。',clearEditor);
  };
  const removeService=(target:ModelService)=>setConfirmation({title:'删除服务与凭证配置？',description:`「${target.name}」与其模型将不再可选；这不会删除以往运行记录。`,label:'删除服务',run:signal=>modelServiceApi.remove(scope,target.id,target.revision,signal),success:'模型服务已删除。',danger:true});
  const removeModel=(target:ModelService,item:ModelEntry)=>setConfirmation({title:'删除这个模型？',description:`会从「${target.name}」移除「${item.name}」；不会自动改用其他模型。`,label:'删除模型',run:signal=>modelServiceApi.removeModel(scope,target.id,item.id,target.revision,signal),success:'模型已删除。',danger:true});
  const probe=(target:ModelService,discovery=false)=>{const endpoint=reviewedModelEndpoint(target);if(!endpoint||!canProbeModelService(listing,target))return;setConfirmation({title:discovery?'读取上游模型目录？':'检查上游连接？',description:`平台会使用「${target.name}」的已保存凭证访问 ${endpoint}/models（配置版本 ${target.revision}），读取上游模型目录。不会提交提示词、发起推理或自动保存发现的模型。`,label:discovery?'确认读取目录':'确认检查连接',run:async signal=>{
    const raw=await (discovery?modelServiceApi.discoverModels(scope,target.id,target.revision,signal):modelServiceApi.connection(scope,target.id,target.revision,signal));
    const result=readModelConnection(raw);if(!result)throw new Error('不可核对');
    if(alive.current&&!signal.aborted)setConnection({id:target.id,revision:target.revision,latency_ms:result.latency_ms,models:discovery?result.models:[]});
  },success:'上游模型目录已响应。未执行模型推理。'});};
  const showUsage=(target:ModelService)=>void mutate(async signal=>{const result=await modelServiceApi.usage(scope,target.id,signal);if(alive.current&&!signal.aborted)setUsage({id:target.id,revision:target.revision,entries:result.items});},'已从平台读取使用记录。',undefined,false);
  const currentConnection=connection?.id===service?.id&&connection?.revision===service?.revision?connection:null;
  const currentUsage=usage?.id===service?.id&&usage?.revision===service?.revision?usage:null;
  return <section className="registry-shell page-enter" aria-label="模型服务管理">
    <header className="registry-head"><div><div className="eyebrow"><SlidersHorizontal size={15}/> MODEL SERVICES</div><h1>模型服务管理<span>.</span></h1><p>维护独立的个人服务、模型和默认偏好。保存配置不会连接服务或发送推理；个人服务由你与供应商结算。</p></div><button type="button" className="button outline" disabled={reading||busy||inferenceBusy} onClick={()=>void refresh(scope)}><RefreshCw size={16}/> 刷新清单</button></header>
    {personal?.platform_manage_available&&<div role="group" className="tabs" aria-label="模型服务权限范围"><button type="button" aria-pressed={scope==='personal'} className={scope==='personal'?'active':''} disabled={busy||inferenceBusy} onClick={()=>view('personal')}>个人 BYOK</button><button type="button" aria-pressed={scope==='platform'} className={scope==='platform'?'active':''} disabled={busy||inferenceBusy} onClick={()=>view('platform')}>平台所有者</button></div>}
    {scope==='platform'&&<p className="model-boundary"><Shield size={17}/> 这是服务端授权的独立平台管理区。管理配置不会开放平台计费或推理。</p>}
    {reading&&<p className="muted" role="status">正在读取模型服务…</p>}{readError&&<p className="banner error" role="alert">{readError}</p>}
    {notice&&<p className={`banner ${notice.kind==='error'?'error':'success'}`} role={notice.kind==='error'?'alert':'status'}>{notice.text}</p>}
    {listing?.available===false&&<section className="panel model-empty"><Cloud size={25}/><h2>此站暂未开放模型服务</h2><p>本页不保存配置，不会连接供应商。现有聊天和运行历史仍可查看。</p></section>}
    {listing?.available&&<>
      <p className="model-boundary" role="status"><Shield size={16}/> 密钥按账号加密保存，不在网页显示。{listing.transport_available?'可手动检查连接和读目录；目录响应不代表推理成功。':'配置管理已开放；上游目录连接当前未开放。'} {canInfer?'个人推理需逐次确认，供应商可能计费。':'本站暂未开放此范围的推理。'}</p>
      <div className="registry-grid">
        <section className="panel model-list"><div className="panel-head"><div><div className="eyebrow">SERVICES / {scope==='personal'?'PERSONAL':'PLATFORM'}</div><h2>服务列表</h2></div><button type="button" className="button primary small-button" disabled={!writable} onClick={()=>{clearEditor();setEditor('new');}}><Plus size={15}/> 新增</button></div>
          {listing.items.length?<ul>{listing.items.map(item=><li key={item.id}><button type="button" className={`model-item ${item.id===chosen&&!editor?'selected':''}`} aria-current={item.id===chosen&&!editor?'page':undefined} disabled={!writable} onClick={()=>{clearEditor();setChosen(item.id);}}><span><strong>{item.name}</strong><small>{providerText[item.provider_kind]} · {item.models.length} 个模型</small></span><span className={`pill ${item.enabled?'green-text':''}`}>{item.enabled?'已启用':'已禁用'}</span></button></li>)}</ul>:<p className="muted">当前范围没有已保存的服务。</p>}
          {listing.default&&<div className="model-default"><strong>已设置默认偏好</strong><small>不会覆盖当前应用的手动选择。</small><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>void mutate(signal=>modelServiceApi.clearDefault(scope,signal),'已清除默认模型偏好。')}>清除默认</button></div>}
        </section>
        <div className="model-content">
          {editor==='new'?<ServiceEditor locked={!writable} save={saveService} cancel={clearEditor}/>:editor==='edit'&&service?<ServiceEditor key={`${service.id}:${service.revision}`} service={service} locked={!writable} save={saveService} cancel={clearEditor}/>:service?<section className="panel model-detail">
            <div className="panel-head"><div><div className="eyebrow">SERVICE DETAILS</div><h2>{service.name}</h2><p className="muted">{providerText[service.provider_kind]} · 版本 {service.revision}</p></div><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>{clearEditor();setEditor('edit');}}>编辑服务</button></div>
            <div className="model-facts"><span className="pill"><KeyRound size={14}/> {service.credential_configured?'已保存凭证，不可回显':'尚无已保存凭证'}</span><span className="pill">{service.enabled?'配置已启用':'配置已禁用'}</span></div>
            {service.base_url&&<p className="model-endpoint muted">端点：<code>{service.base_url}</code></p>}
            {!reviewedModelEndpoint(service)&&<p className="muted">此地址仅用于保存配置，不能连接、读取上游目录或执行推理。</p>}
            <div className="model-subheading"><h3>模型配置</h3><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>{setCandidateModel('');setModelEditor('new');}}><Plus size={15}/> 添加模型</button></div>
            {currentConnection&&<section className="model-discovery" aria-label="上游目录响应"><p className="muted">收到目录响应 · {currentConnection.latency_ms.toLocaleString('zh-CN')} 毫秒。目录不代表模型能生成。不自动保存。</p>{!!currentConnection.models.length&&<ul>{currentConnection.models.map(id=><li key={id}><code>{id}</code><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>{setCandidateModel(id);setModelEditor('new');}}>填入模型 ID</button></li>)}</ul>}</section>}
            {modelEditor==='new'&&<ModelEditor key={`${service.id}:${service.revision}:new:${candidateModel}`} suggestedModel={candidateModel} locked={!writable} save={saveModel} cancel={()=>setModelEditor(null)}/>}
            {service.models.length?service.models.map(item=><article className="model-row" key={item.id}><div className="model-row-head"><div><strong>{item.name}</strong><small className="muted break-all">{item.model}</small>{scope==='platform'&&item.pricing&&<small className="muted">价格版本 v{item.pricing.price_version} · 输入 {formatMinorRate(item.pricing.input_minor_per_1k)} · 输出 {formatMinorRate(item.pricing.output_minor_per_1k)}{item.quota?.daily_request_limit!==undefined?` · 日限 ${item.quota.daily_request_limit} 次`:''}</small>}</div><span className="pill">{item.enabled?'已启用':'已禁用'}</span></div>
              {modelEditor===item.id?<ModelEditor key={`${item.id}:${service.revision}`} model={item} locked={!writable} save={saveModel} cancel={()=>setModelEditor(null)}/>:pricingEditor===item.id&&scope==='platform'?<PricingEditor key={`price:${item.id}:${service.revision}`} model={item} revision={service.revision} locked={!writable} save={async input=>{await mutate(signal=>modelServiceApi.setPlatformPricing(service.id,item.id,input,signal),'平台模型定价与额度已更新（生成新价格版本）。',clearEditor);}} cancel={()=>setPricingEditor(null)}/>:<div className="model-actions"><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>{setPricingEditor(null);setModelEditor(item.id);}}>编辑模型</button>{scope==='platform'&&<button type="button" className="button outline small-button" disabled={!writable} onClick={()=>{setModelEditor(null);setPricingEditor(item.id);}}>定价与额度</button>}{scope==='personal'&&<button type="button" className="button outline small-button" disabled={!writable||!reviewedModelEndpoint(service)||!service.enabled||!item.enabled||listing.default?.model_id===item.id} onClick={()=>void mutate(signal=>modelServiceApi.setDefault(scope,{service_id:service.id,model_id:item.id},signal),'已保存默认模型偏好。当前任务不会自动改选。')}>{listing.default?.model_id===item.id?'已设默认':'设为默认'}</button>}{scope==='personal'&&<button type="button" className="button outline small-button" disabled={!writable||!canInfer||!reviewedModelEndpoint(service)||!item.enabled||!service.enabled||!service.credential_configured} onClick={()=>{setTestModel(item.id);setModelEditor(null);}}>推理试用</button>}<button type="button" className="button outline small-button" disabled={!writable} onClick={()=>removeModel(service,item)}><Trash2 size={14}/> 删除</button></div>}
            </article>):<p className="muted">尚未添加模型。填写供应商实际提供的模型 ID；保存不会进行推理。</p>}
            {testing&&<ModelServiceInference key={`${service.id}:${service.revision}:${testing.id}`} service={service} model={testing} allowed={canInfer&&!!reviewedModelEndpoint(service)&&!busy&&!reading&&!readError&&service.enabled&&service.credential_configured&&testing.enabled} onClose={()=>setTestModel(null)} onPendingChange={setInferenceBusy}/>}
            <div className="model-detail-footer model-actions"><button type="button" className="button outline small-button" disabled={!writable||!canProbeModelService(listing,service)} onClick={()=>probe(service)}><Link2 size={14}/> 检查连接</button><button type="button" className="button outline small-button" disabled={!writable||!canProbeModelService(listing,service)} onClick={()=>probe(service,true)}><RefreshCw size={14}/> 读取上游目录</button><button type="button" className="button outline small-button" disabled={!writable} onClick={()=>showUsage(service)}><Activity size={14}/> 查看使用记录</button><button type="button" className="button danger small-button" disabled={!writable} onClick={()=>removeService(service)}><Trash2 size={14}/> 删除服务</button></div>
            {currentUsage&&<section className="model-usage" aria-label="供应商报告的用量"><h3>供应商报告的用量</h3><p className="muted">最近 30 日最多显示 50 条已确认回执。不是供应商账单，不显示请求正文或凭证。</p>
              {currentUsage.entries.length?<div className="table-scroll"><table><thead><tr><th>回执时间</th><th>用途</th><th>模型</th><th>输入 / 输出 / 合计 tokens</th><th>站内点数</th></tr></thead><tbody>{currentUsage.entries.map((entry,index)=><tr key={`${entry.reported_at}:${entry.model_id}:${index}`}><td>{when(entry.reported_at)}</td><td>{{inference_test:'推理试用',chat:'对话',copy:'文案',livetalking_text:'台词'}[entry.purpose]}</td><td>{service.models.find(item=>item.id===entry.model_id)?.name||entry.model_id.slice(0,15)}</td><td>{entry.input_tokens.toLocaleString('zh-CN')} / {entry.output_tokens.toLocaleString('zh-CN')} / {entry.total_tokens.toLocaleString('zh-CN')}</td><td>0 点</td></tr>)}</tbody></table></div>:<p className="model-boundary" role="status">没有可核对的用量回执；这不代表供应商账单为零。</p>}
            </section>}

          </section>:<section className="panel model-empty"><KeyRound size={24}/><h2>添加一个服务以开始</h2><p>用自己的供应商凭证及模型 ID。平台既不自动换用其他密钥，也不默认开始计费调用。</p></section>}
        </div>
      </div>
    </>}
    {confirmation&&<div className="modal-backdrop"><section className="panel modal model-confirm" role="alertdialog" aria-modal="true" aria-labelledby="registry-confirm-title" aria-describedby="registry-confirm-description"><h2 id="registry-confirm-title">{confirmation.title}</h2><p id="registry-confirm-description">{confirmation.description}</p><div className="model-actions"><button type="button" className="button outline" autoFocus onClick={()=>setConfirmation(null)}>取消</button><button type="button" className={`button ${confirmation.danger?'danger':'primary'}`} disabled={!writable} onClick={()=>{const choice=confirmation;setConfirmation(null);void mutate(choice.run,choice.success,choice.danger?clearEditor:undefined,!!choice.danger);}}>{confirmation.label}</button></div></section></div>}
  </section>;
}
