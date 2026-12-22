'use client';

import {ArrowRight,RefreshCw,Shield,X} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import {ApiError} from './api-client';
import {createModelInferenceId,isUnknownInference,modelServiceApi} from './model-service-client';
import type {ModelDispatchView,ModelInferenceResult,ModelEntry,ModelService} from './model-service-client';
import {modelTextBytes,validModelPrompt} from './model-service-policy';

type Attempt={id:string;state:'sending'|'unknown'|'confirmed';result?:ModelInferenceResult;record?:ModelDispatchView};
const token=(v:number)=>v.toLocaleString('zh-CN');
function notSent(error:unknown){
  if(error instanceof ApiError&&error.code==='model_revision_conflict')return '服务配置已变更。没有发送本次文本；请关闭并手动刷新后再选择。';
  if(error instanceof ApiError&&error.code==='model_inference_unavailable')return '当前站点未开放模型推理。没有发送本次文本。';
  if(error instanceof ApiError&&error.status===429)return '请求受到限额约束。没有自动重发。';
  return '平台拒绝本次请求。没有切换供应商或自动重发。';
}
export function ModelServiceInference({service,model,allowed,onClose,onPendingChange}:{service:ModelService;model:ModelEntry;allowed:boolean;onClose:()=>void;onPendingChange:(busy:boolean)=>void}){
  const [prompt,setPrompt]=useState(''),[consent,setConsent]=useState(false),[attempt,setAttempt]=useState<Attempt|null>(null);
  const [checking,setChecking]=useState(false),[error,setError]=useState('');
  const active=useRef<AbortController|null>(null);
  useEffect(()=>()=>active.current?.abort(),[]);
  const submit=async(event:FormEvent)=>{
    event.preventDefault();if(!allowed||!consent||active.current||attempt||!validModelPrompt(prompt))return;
    let id:string;try{id=createModelInferenceId();}catch{setError('无法安全生成请求编号，未发送本次文本。');return;}
    const op=new AbortController();active.current=op;onPendingChange(true);setError('');setConsent(false);setAttempt({id,state:'sending'});
    try{
      const result=await modelServiceApi.test(service.id,{model_id:model.id,revision:service.revision,consent:true,idempotency_key:id,text:prompt},op.signal);
      if(!op.signal.aborted)setAttempt({id,state:'confirmed',result});
    }catch(problem){
      if(op.signal.aborted)return;
      if(isUnknownInference(problem)){setAttempt({id,state:'unknown'});setError('未收到确认。供应商仍可能已收到文本并计费；只核对此编号，不自动重试。');}
      else{setAttempt(null);setError(notSent(problem));}
    }finally{if(active.current===op)active.current=null;if(!op.signal.aborted)onPendingChange(false);}
  };
  const verify=async()=>{
    if(!attempt||attempt.state==='sending'||active.current)return;
    const id=attempt.id,op=new AbortController();active.current=op;onPendingChange(true);setChecking(true);setError('');
    try{
      const record=await modelServiceApi.inferenceStatus(id,op.signal);
      if(!op.signal.aborted)setAttempt(current=>current?.id===id?{...current,record}:current);
    }catch(problem){
      if(!op.signal.aborted)setError(problem instanceof ApiError&&problem.status===404?'没有查到此编号的回执，不能据此认定供应商未收到请求。':'暂时无法读取回执；不会重发。');
    }finally{if(active.current===op)active.current=null;if(!op.signal.aborted){setChecking(false);onPendingChange(false);}}
  };
  const tokens=attempt?.result?.usage||attempt?.record?.usage;
  const bytes=modelTextBytes(prompt);
  return <section className="model-inference" aria-label="个人服务推理试用">
    <div className="panel-head"><div><div className="eyebrow">PERSONAL BYOK / ONE REQUEST</div><h3>试用模型推理</h3></div><button type="button" className="icon-button" aria-label="关闭推理试用" disabled={attempt?.state==='sending'||checking} onClick={onClose}><X size={17}/></button></div>
    <p className="muted">{service.name} · {model.name}（<code>{model.model}</code>）· 版本 {service.revision}{service.base_url?<> · 目标：<code>{`${service.base_url}/chat/completions`}</code></>:null}</p>
    {!allowed&&!attempt&&<p className="model-boundary" role="status"><Shield size={16}/> 此配置或站点当前不可推理；没有发送请求。</p>}
    <form onSubmit={event=>void submit(event)}>
      <label>本次发送的文本<textarea rows={4} value={prompt} maxLength={4000} onChange={e=>{setPrompt(e.target.value);setConsent(false);}} disabled={!allowed||!!attempt} aria-describedby="registry-test-bytes"/></label>
      <small id="registry-test-bytes" className={bytes>4000?'error-text':'muted'}>{bytes.toLocaleString('zh-CN')} / 4,000 UTF-8 字节。请勿输入凭证或不应发送给供应商的资料。</small>
      <label className="model-check"><input type="checkbox" checked={consent} disabled={!allowed||!!attempt} onChange={e=>setConsent(e.target.checked)}/> 我同意将这里显示的文本发给所选服务商。供应商可能单独计费；本次不扣 AetherHub 钱包点数。</label>
      <button type="submit" className="button primary small-button" disabled={!allowed||!consent||!!attempt||!validModelPrompt(prompt)}>{attempt?.state==='sending'?'正在等待一次响应…':'确认发送一次推理'} <ArrowRight size={15}/></button>
    </form>
    {error&&<p className="error-text" role="alert">{error}</p>}
    {attempt&&attempt.state!=='sending'&&<div className="model-inference-receipt" aria-label="推理回执">
      <p className="muted break-all">请求编号：<code>{attempt.id}</code></p>
      {attempt.result?<><h4>供应商返回的文本</h4><pre>{attempt.result.text}</pre><p className="muted">文本只在此页显示，重新核对回执不会取回原输出。</p></>:<p role="status">{attempt.record?.status==='confirmed'?'平台已核对供应商回复完成，但不保存原输出。':attempt.record?.status==='pending'?'平台已占用请求编号，供应商结果未确认。':'供应商结果未确认。不会重发或换用其他服务。'}</p>}
      {tokens?<p>供应商报告：输入 {token(tokens.input_tokens)} · 输出 {token(tokens.output_tokens)} · 合计 {token(tokens.total_tokens)} tokens。</p>:<p className="muted">没有可核对的供应商 token 回执；这不能证明免费或没有扣费。</p>}
      <button type="button" className="button outline small-button" disabled={checking} onClick={()=>void verify()}><RefreshCw size={14}/> {checking?'正在核对…':'核对同一编号'}</button>
    </div>}
  </section>;
}
