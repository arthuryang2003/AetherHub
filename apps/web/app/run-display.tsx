'use client';

import {Check, Clipboard, Download, LoaderCircle} from 'lucide-react';
import {useState} from 'react';
import {errorText,isFinal,Result,resultSource,Run,Status,when} from './api-client';
import {isModelMode,modelLabel} from './model-providers';

const stages=[{id:'PENDING',label:'排队',help:'等待任务分配。'},{id:'PREPARING',label:'准备',help:'准备运行环境；未就绪不代表已开始。'},{id:'RUNNING',label:'运行',help:'任务正在执行，可关闭页面后回到记录。'},{id:'STOPPING',label:'回收',help:'停止请求已受理，等待资源释放。'},{id:'SUCCEEDED',label:'结束',help:'最终状态以 Core 结算为准。'}] as const;
const rank:Record<Status,number>={PENDING:0,PREPARING:1,RUNNING:2,STOPPING:3,RECONCILING:3,SUCCEEDED:4,STOPPED:4,EXPIRED:4,FAILED:-1};

export function reconciliationText(run:Run){
  if(run.mode==='live-trial')return '真实媒体已停用，但尚无可核对的执行器释放回执。工作站试用不扣商户点数，也未申请云资源。';
  return isModelMode(run.mode)?`${modelLabel[run.mode]} 的上游执行或用量回执尚未确认。请查看本任务的后续状态；平台不会自动重发、切换服务或显示替代结果。`:'远端资源释放尚未确认，平台仍在核对。不能视为已停止计费。';
}

function TrialReceipt({run}:{run:Run}){
  const deadline=run.execution_deadline||run.startup_deadline;
  const released=run.worker_release_reported_at;
  const notClaimed=!deadline&&(run.status==='EXPIRED'||run.status==='STOPPED');
  return <div className="progress-meta" role="status"><span>{deadline?`${run.execution_deadline?'执行':'启动'}截止 ${when(deadline)}`:'尚无执行时限'}</span><span>{released?`工作站执行器报告已释放 ${when(released)}`:notClaimed?'未记录执行器领用':'未收到执行器释放回执'}</span></div>;
}

export function RunProgress({run,stale}:{run:Run;stale?:boolean}){
  const step=rank[run.status];
  return <section className="run-progress" aria-label="任务进度"><div className="progress-meta"><strong>任务进度</strong><span>{stale?'实时连接未确认 · ':''}{run.mode==='live-trial'?'最近读取状态':'最近服务端更新'} {when(run.updated_at)}</span></div>{isModelMode(run.mode)&&run.provider_model&&<p className="launch-mode">已锁定模型：{modelLabel[run.mode]} · {run.provider_model}</p>}{run.status!=='FAILED'&&<ol>{stages.map((stage,i)=><li key={stage.id} className={i===step?'current':''} aria-current={i===step?'step':undefined} title={run.mode==='live-trial'&&i===2?'真实媒体只接入一次；关闭页面后不会重连。':stage.help}><span aria-hidden>{i===step&&!isFinal(run)?<LoaderCircle size={14}/>:i===step?<Check size={14}/>:i+1}</span>{i===3&&isModelMode(run.mode)?'核对':stage.label}</li>)}</ol>}{run.stop_requested_at&&<div className="progress-meta"><span>停止受理 {when(run.stop_requested_at)}</span>{run.mode!=='live-trial'&&run.released_at&&<span>资源释放 {when(run.released_at)}</span>}</div>}{run.mode==='live-trial'&&<TrialReceipt key={run.id} run={run}/>}</section>;
}

export function RunOutput({result,runId}:{result:Result;runId?:string}){
  const [message,setMessage]=useState('');
  const clone=async()=>{try{await navigator.clipboard.writeText(result.text);setMessage('已复制结果。');}catch(error){setMessage(`复制失败：${errorText(error)}`);}};
  const save=()=>{
    const url=URL.createObjectURL(new Blob([result.text],{type:'text/plain;charset=utf-8'}));
    const link=document.createElement('a');link.href=url;link.download=`AetherHub-${runId||'preview'}.txt`;link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
  };
  return <section className="copy-result"><div className="progress-meta"><strong>文本结果</strong><span className="pill">来源：{resultSource(result.source)}</span></div><pre>{result.text}</pre><div className="result-actions"><button className="button outline" onClick={()=>void clone()}><Clipboard size={15}/> 复制结果</button><button className="button outline" onClick={save}><Download size={15}/> 下载文本</button></div>{message&&<p role="status">{message}</p>}</section>;
}
