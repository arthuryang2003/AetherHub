'use client';

import {useCallback,useEffect,useId,useRef,useState} from 'react';
import {ApiError} from './api-client';
import {createModelInferenceId,isUnknownInference,modelServiceApi} from './model-service-client';
import type {ModelInferenceRequest,ModelInferenceResult,ModelInferenceTurn,ModelReference,ModelService} from './model-service-client';
import {reviewedModelEndpoint} from './model-service-policy';

export type ModelRunReference=ModelReference & {scope:'personal';revision:number};
type Selected={service_id:string;revision:number;model_id:string};
type Registry=Awaited<ReturnType<typeof modelServiceApi.list>>;

export function eligibleModelServices(registry:Registry|null){
  if(registry?.available!==true||registry.inference_available!==true||!Array.isArray(registry.items))return [];
  return registry.items.filter(service=>service.scope==='personal'&&service.enabled===true&&service.credential_configured===true&&reviewedModelEndpoint(service)!==null&&
    Number.isSafeInteger(service.revision)&&service.revision>0&&Array.isArray(service.models)&&service.models.some(model=>model.enabled===true));
}

export function resolveModelRunSelection(services:readonly ModelService[],selected:Selected|null):ModelRunReference|null{
  if(!selected?.model_id)return null;
  const service=services.find(item=>item.id===selected.service_id&&item.revision===selected.revision);
  return service?.models.some(model=>model.id===selected.model_id&&model.enabled===true)
    ?{scope:'personal',service_id:service.id,model_id:selected.model_id,revision:service.revision}:null;
}

export function useModelRunSelector(active:boolean){
  const [registry,setRegistry]=useState<Registry|null>(null);
  const [status,setStatus]=useState<'idle'|'loading'|'ready'|'error'>('idle');
  const [selected,setSelected]=useState<Selected|null>(null);
  const request=useRef<AbortController|null>(null);
  const reset=useCallback(()=>setSelected(null),[]);
  const refresh=useCallback(()=>{
    request.current?.abort();setRegistry(null);setSelected(null);
    if(!active){setStatus('idle');return;}
    const controller=new AbortController();request.current=controller;setStatus('loading');
    void modelServiceApi.list('personal',controller.signal).then(value=>{
      if(controller.signal.aborted)return;
      setRegistry(value);setStatus('ready');
    }).catch(()=>{
      if(controller.signal.aborted)return;
      setStatus('error');
    });
  },[active]);
  useEffect(()=>{refresh();return()=>request.current?.abort();},[refresh]);
  const services=active&&status==='ready'?eligibleModelServices(registry):[];
  const service=services.find(item=>item.id===selected?.service_id&&item.revision===selected.revision);
  const reference=resolveModelRunSelection(services,selected);
  const models=service?.models.filter(item=>item.enabled===true)||[];
  const model=models.find(item=>item.id===reference?.model_id);
  const pickService=(id:string)=>{
    const item=services.find(candidate=>candidate.id===id);
    setSelected(item?{service_id:item.id,revision:item.revision,model_id:''}:null);
  };
  const pickModel=(id:string)=>{
    if(service)setSelected({service_id:service.id,revision:service.revision,model_id:models.some(item=>item.id===id)?id:''});
  };
  const defaultReference=registry?.default;
  const defaultService=services.find(item=>item.id===defaultReference?.service_id&&item.models.some(model=>model.id===defaultReference.model_id&&model.enabled===true));
  const chooseDefault=defaultService&&defaultReference?()=>setSelected({service_id:defaultService.id,revision:defaultService.revision,model_id:defaultReference.model_id}):undefined;
  const note=!active?'模型调用未启用。':status==='error'?'暂无法读取模型服务。':status==='loading'||status==='idle'?'正在检查模型服务…':registry?.available!==true?'模型服务管理当前不可用。':registry.inference_available!==true?'模型调用暂未开放。':!services.length?'没有可用于本次运行的个人模型。请先在「模型服务管理」启用已审核的服务和模型。':'';
  return {services,service,models,model,reference,pickService,pickModel,note,refresh,reset,defaultReference,chooseDefault,ready:active&&status==='ready'&&registry?.available===true&&registry.inference_available===true,reloadAvailable:active&&status!=='loading'};
}

export function ModelRunSelector({picker,disabled=false,className,onChange}:{picker:ReturnType<typeof useModelRunSelector>;disabled?:boolean;className?:string;onChange?:()=>void}){
  const id=useId();
  return <div className={className} role="group" aria-label="本次运行使用的个人模型服务">
    <label htmlFor={`${id}-service`}>模型服务</label><select id={`${id}-service`} value={picker.service?.id||''} disabled={disabled||!picker.services.length} onChange={event=>{onChange?.();picker.pickService(event.target.value);}}>
      <option value="">选择模型服务</option>{picker.services.map(service=><option key={service.id} value={service.id}>{service.name}</option>)}
    </select>
    <label htmlFor={`${id}-model`}>模型</label><select id={`${id}-model`} value={picker.reference?.model_id||''} disabled={disabled||!picker.models.length} onChange={event=>{onChange?.();picker.pickModel(event.target.value);}}>
      <option value="">选择模型</option>{picker.models.map(model=><option key={model.id} value={model.id}>{model.name} · {model.model}{picker.defaultReference?.service_id===picker.service?.id&&picker.defaultReference?.model_id===model.id?'（已保存的默认值）':''}</option>)}
    </select>
    {picker.chooseDefault&&(picker.reference?.service_id!==picker.defaultReference?.service_id||picker.reference?.model_id!==picker.defaultReference?.model_id)&&<button type="button" className="button outline small-button" disabled={disabled} onClick={()=>{onChange?.();picker.chooseDefault?.();}}>选择账号已保存的默认模型</button>}
    {picker.note&&<p className="muted" role="status">{picker.note}</p>}
    {picker.reloadAvailable&&<button type="button" className="button outline small-button" disabled={disabled} onClick={()=>{onChange?.();picker.refresh();}}>刷新模型服务</button>}
  </div>;
}

export const modelTextBytes=(text:string)=>new TextEncoder().encode(text).length;
export const modelTurnText=(text:string)=>text.trim()&&modelTextBytes(text.trim())<=4000?text.trim():'';
type Picker=ReturnType<typeof useModelRunSelector>;
type StatusReceipt=Awaited<ReturnType<typeof modelServiceApi.inferenceStatus>>;

export function useModelDispatch(purpose:ModelInferenceRequest['purpose']){
  const [busy,setBusy]=useState(false),[problem,setProblem]=useState(''),[unknownKey,setUnknownKey]=useState<string|null>(null);
  const [receipt,setReceipt]=useState<StatusReceipt|null>(null),[reading,setReading]=useState(false),[receiptError,setReceiptError]=useState('');
  const locked=useRef(false),uncertain=useRef(false),statusRequest=useRef<AbortController|null>(null),alive=useRef(false);
  useEffect(()=>{alive.current=true;return()=>{alive.current=false;statusRequest.current?.abort();};},[]);
  const submit=async(picker:Picker,messages:ModelInferenceTurn[],allowed:boolean):Promise<ModelInferenceResult|undefined>=>{
    if(locked.current||uncertain.current||!allowed||!picker.reference||!picker.ready||!messages.length)return;
    let requestId:string;
    try{requestId=createModelInferenceId();}catch{setProblem('当前页面无法生成安全请求编号，未提交。');return;}
    locked.current=true;setBusy(true);setProblem('');
    try{
      const result=await modelServiceApi.infer({purpose,model_service:picker.reference,consent:true,idempotency_key:requestId,messages});
      if(alive.current)return result;
    }catch(error){
      if(!alive.current)return;
      if(isUnknownInference(error)){
        uncertain.current=true;setUnknownKey(requestId);setProblem('模型调用结果未确认；供应商可能已处理并独立计费。已停止再次提交，只可核对回执。');
      }else if(error instanceof ApiError&&error.code==='model_revision_conflict'){
        picker.reset();setProblem('模型服务配置已变更。未自动重新提交，请刷新并检查新版本。');
      }else if(error instanceof ApiError&&error.status===429)setProblem('已达到调用上限。未自动重试。');
      else if(error instanceof ApiError&&error.status===503)setProblem('模型调用未开放或当前不可用，未自动切换服务。');
      else setProblem('模型请求未能完成。没有自动重试或切换服务。');
    }finally{locked.current=false;if(alive.current)setBusy(false);}
  };
  const check=async()=>{
    if(!unknownKey||statusRequest.current)return;
    const controller=new AbortController();statusRequest.current=controller;setReading(true);setReceiptError('');
    try{const value=await modelServiceApi.inferenceStatus(unknownKey,controller.signal);if(alive.current&&!controller.signal.aborted)setReceipt(value);}
    catch{if(alive.current&&!controller.signal.aborted)setReceiptError('暂时找不到可核对的回执，并不表示供应商未收到请求。');}
    finally{statusRequest.current=null;if(alive.current&&!controller.signal.aborted)setReading(false);}
  };
  return {submit,check,busy,unknownKey,problem,receipt,reading,receiptError};
}

export function ModelRequestReceipt({action}:{action:ReturnType<typeof useModelDispatch>}){
  const status=action.receipt?.status;
  return <>{action.problem&&<p className="error-text" role="alert">{action.problem}</p>}
    {action.unknownKey&&<div role="status"><small>查询编号：<code>{action.unknownKey}</code></small><br/><button type="button" className="button outline small-button" onClick={()=>void action.check()} disabled={action.reading}>{action.reading?'正在核对…':'只读核对回执'}</button>
      {status&&<p className="muted">{status==='confirmed'?'供应商回执已确认；输出未被保存，无法在此找回。':status==='pending'?'供应商回执仍待确认。':'供应商结果仍未确认。'}</p>}
      {action.receiptError&&<p className="muted">{action.receiptError}</p>}
    </div>}
  </>;
}

export function useModelConsent(key:string){
  const [approved,setApproved]=useState('');
  const approval=useRef('');
  useEffect(()=>{if(approval.current!==key){approval.current='';setApproved('');}},[key]);
  const change=(value:boolean)=>{approval.current=value&&key?key:'';setApproved(approval.current);};
  const claim=()=>{
    if(!key||approval.current!==key)return false;
    change(false);
    return true;
  };
  return {checked:!!key&&approved===key,change,claim};
}

export function ModelRequestConsent({picker,messages,checked,onChange,disabled}:{picker:Picker;messages:readonly ModelInferenceTurn[];checked:boolean;onChange:(value:boolean)=>void;disabled:boolean}){
  if(!picker.reference||!picker.service||!picker.model)return null;
  const endpoint=reviewedModelEndpoint(picker.service);
  if(!endpoint)return null;
  return <div className="permissions">
    <p>发送至：<strong>{picker.service.name} · {picker.model.model}</strong>（{picker.service.provider_kind}，修订 {picker.reference.revision}） · <code>{endpoint}/chat/completions</code></p>
    <details><summary>核对本次发送的文字（{messages.length} 条）</summary>{messages.map((message,i)=><div key={i}><small>{message.role==='assistant'?'模型回复':'用户输入'}</small><pre style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{message.content}</pre></div>)}</details>
    <label className="check-label"><input type="checkbox" checked={checked} disabled={disabled||!messages.length} onChange={event=>onChange(event.target.checked)}/> 我同意使用此账号已保存的 API Key 将列出的文字发送给此供应商。供应商可能独立计费；AetherHub 不扣点。</label>
  </div>;
}

export function ModelTextGenerator({purpose,prompt,title,onUse}:{purpose:'copy'|'livetalking_text';prompt:string;title:string;onUse?:(value:string)=>void}){
  const [open,setOpen]=useState(false),[result,setResult]=useState<ModelInferenceResult|null>(null);
  const picker=useModelRunSelector(open),action=useModelDispatch(purpose);
  const text=modelTurnText(prompt);
  const messages:ModelInferenceTurn[]=text?[{role:'user',content:text}]:[];
  const consentKey=picker.reference&&text?JSON.stringify([picker.reference,text]):'';
  const consent=useModelConsent(consentKey);
  const blocked=action.busy||!!action.unknownKey;
  const generate=async()=>{
    if(blocked||!consent.claim())return;
    setResult(null);
    const response=await action.submit(picker,messages,true);
    if(response)setResult(response);
  };
  return <section className="panel owned-player" aria-label={title}>
    <h2>{title}</h2><p className="muted">可选。模型只生成文字，不会启动应用、调用算力节点或自动播报。</p>
    {!open?<button type="button" className="button outline" onClick={()=>setOpen(true)}>设置本次模型调用</button>:<>
      <ModelRunSelector picker={picker} disabled={blocked} onChange={()=>consent.change(false)}/>
      {!text&&<p className="muted">请填写要发送的文字（最多 4,000 UTF-8 字节）。</p>}
      <ModelRequestConsent picker={picker} messages={messages} checked={consent.checked} onChange={consent.change} disabled={blocked}/>
      <button type="button" className="button primary" disabled={!consent.checked||!text||blocked} onClick={()=>void generate()}>{action.busy?'正在等待模型回执…':'明确发送并生成'}</button>
      <ModelRequestReceipt action={action}/>
      {result&&<div><h3>模型返回文字</h3><pre style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{result.text}</pre><p className="muted">AetherHub 扣点 0{result.usage?` · 供应商报告 ${result.usage.total_tokens} token`:' · 未收到供应商用量'}</p>
        {onUse&&<button type="button" className="button outline" onClick={()=>onUse(result.text)}>填入可编辑草稿</button>}
      </div>}
    </>}
  </section>;
}
