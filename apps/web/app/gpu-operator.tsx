'use client';

import {CircleStop,ClipboardCheck,Cpu,FlaskConical,LockKeyhole,RefreshCcw,Shield} from 'lucide-react';
import {useCallback,useEffect,useRef,useState} from 'react';
import {ApiError,api,body,errorText,esc,money,when} from './api-client';

import {canStopGpu as canStop,gpuEvidenceTimings,gpuMaxExecutionMs,gpuMaxTotalFen,gpuStatusLabels as labels,verifiedGpuResult,watchableGpu as watchable} from './gpu-evidence';
import type {GpuJob as Job} from './gpu-evidence';
const newest=(jobs:Job[],updated:Job)=>{
  const current=jobs.find(job=>job.id===updated.id);
  if(current&&Date.parse(current.updated_at)>Date.parse(updated.updated_at))return jobs;
  return [updated,...jobs.filter(job=>job.id!==updated.id)];
};

export function GpuOperator({available}:{available:boolean|undefined}){
  const [jobs,setJobs]=useState<Job[]>([]);
  const [selected,setSelected]=useState<string>();
  const [access,setAccess]=useState<'loading'|'allowed'|'restricted'|'unavailable'>('loading');
  const [confirm,setConfirm]=useState(false);
  const [busy,setBusy]=useState('');
  const [problem,setProblem]=useState('');
  const [notice,setNotice]=useState('');
  const [stale,setStale]=useState(false);
  const reserveKey=useRef<string|null>(null);
  const writing=useRef(false);
  const job=jobs.find(item=>item.id===selected)||jobs[0];
  const read=useCallback(async(signal?:AbortSignal)=>{
    try{
      const response=await api<{items:Job[]}>('/gpu/jobs',{signal});
      if(signal?.aborted)return;
      setJobs(current=>(response.items||[]).reduce(newest,current));setAccess('allowed');setStale(false);
    }catch(error){
      if(signal?.aborted)return;
      setStale(true);
      if(error instanceof ApiError&&[403,404,503].includes(error.status)){setJobs([]);setAccess(error.status===403?'restricted':'unavailable');}
      else{setAccess(previous=>previous==='loading'?'unavailable':previous);setProblem(errorText(error));}
    }
  },[]);
  useEffect(()=>{const controller=new AbortController();void read(controller.signal);return()=>controller.abort();},[read]);
  const jobId=job?.id,active=Boolean(job&&watchable(job));
  useEffect(()=>{
    if(!jobId||!active)return;
    const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const refresh=async()=>{try{
      const result=await api<Job>(`/gpu/jobs/${esc(jobId)}`,{signal:controller.signal});
      if(!controller.signal.aborted){setJobs(current=>newest(current,result));setStale(false);}
    }catch(error){if(controller.signal.aborted)return;if(error instanceof ApiError&&[401,403,404].includes(error.status)){void read(controller.signal);return;}setStale(true);}
    if(!controller.signal.aborted)timer=setTimeout(refresh,4000);};
    timer=setTimeout(refresh,4000);
    return()=>{controller.abort();clearTimeout(timer);};
  },[jobId,active,read]);
  const operation=async(kind:'reserve'|'stop',fn:()=>Promise<void>)=>{
    if(writing.current)return;
    writing.current=true;setBusy(kind);setNotice('');setProblem('');
    try{await fn();}catch(error){setProblem(errorText(error));}finally{writing.current=false;setBusy('');}
  };
  const reserve=()=>operation('reserve',async()=>{
    if(!confirm||available!==true||access!=='allowed'||jobs.length>0)return;
    reserveKey.current??=crypto.randomUUID();
    const result=await api<Job>('/gpu/jobs',{...body({confirm:true}),headers:{'Idempotency-Key':reserveKey.current}});
    setJobs(current=>newest(current,result));setSelected(result.id);setConfirm(false);setNotice('预约已创建；没有因此租卡、跑任务或发生费用。');setStale(false);
  });
  const stop=()=>operation('stop',async()=>{
    if(!job||!canStop(job))return;
    const result=await api<Job>(`/gpu/jobs/${esc(job.id)}/stop`,body({}));
    setJobs(current=>newest(current,result));setStale(false);
    setNotice(result.status==='CANCELED'?'已取消未派发的预约。':'已提交停止请求；只有供应商释放凭证能确认停费。');
  });
  const proven=verifiedGpuResult(job);
  const timing=job?.release_verified?gpuEvidenceTimings(job):null;
  const seconds=(ms:number)=>`${(ms/1000).toLocaleString('zh-CN',{maximumFractionDigits:3})} 秒`;
  return <section className="section-page page-enter"><div className="eyebrow"><FlaskConical size={15}/> VERIFIED COMPUTE / OPERATOR ONLY</div><h1>真实 GPU 验收<span>.</span></h1><p>限定一次的固定 CUDA 矩阵计算。仅供已授权操作员，不是公众显卡试用或任意代码执行。</p>
    <div className="panel gpu-policy"><div className="panel-head"><h2><Shield size={18}/> 使用边界</h2><span className="pill">{available===true?'本账号可预约':available===undefined?'正在确认资格':'未开放预约'}</span></div><ul><li>预约不会分配 GPU、扣除点数或产生云端费用。只有授权执行器核验后才能派发。</li><li>CUDA 代码执行最多 {seconds(gpuMaxExecutionMs)}；冷启动和回收单独计时。含全部费用的预算上限为 {money(gpuMaxTotalFen)}；无法确认上限或释放规则时，不能租卡。</li><li>没有 CPU、模板或模拟回退。向供应商请求结果不明时，保留任务用于核对，不自动重发。</li></ul></div>
    {problem&&<div className="banner error" role="alert">{problem}</div>}{notice&&<div className="banner" role="status">{notice}</div>}
    <section className="panel gpu-queue"><div className="panel-head"><div><div className="eyebrow">GPU JOB RECORD</div><h2>预约与任务</h2></div><button className="button outline small-button" onClick={()=>void read()}><RefreshCcw size={15}/> 刷新状态</button></div>
      {access!=='allowed'?<div className="empty"><LockKeyhole size={26}/><p role="status">{access==='loading'?'正在读取验收记录…':access==='restricted'?'当前账号不是验收操作员。':'GPU 验收接口未开放或暂不可用。未启动任务。'}</p></div>:!job?<div className="gpu-reserve"><p>还没有验收任务。固定计算只验证设备运行与释放证据，不提供用户自定义脚本。</p><label><input type="checkbox" checked={confirm} disabled={available!==true||!!busy} onChange={e=>setConfirm(e.target.checked)}/> 我确认仅创建一次无费用的固定任务预约，并且不会自动派发。</label><button className="button primary" disabled={!confirm||available!==true||!!busy} onClick={()=>void reserve()}><Cpu size={16}/> {busy==='reserve'?'预约中…':'创建一次预约'}</button></div>:<>
        {jobs.length>1&&<label className="gpu-select">验收任务<select value={job.id} onChange={e=>setSelected(e.target.value)}>{jobs.map(item=><option key={item.id} value={item.id}>{labels[item.status]||item.status} · {item.id}</option>)}</select></label>}
        <div className="gpu-status"><div><span className="pill">{labels[job.status]||job.status}</span><p className="break-all">{job.id}</p><p className="muted">{stale?'状态可能已过时 · ':''}最近服务端更新 {when(job.updated_at)}</p></div><button className="button danger" disabled={!canStop(job)||!!busy} onClick={()=>void stop()}><CircleStop size={16}/> {busy==='stop'?'正在请求…':job.status==='RESERVED'?'取消预约':'请求停止'}</button></div>
        {job.status==='RECONCILING'&&<div className="banner warning" role="status">外部执行、资源释放或最终费用仍需核对。请勿重新派发，也不要将待对账视为完整验收通过。</div>}
        {job.error&&<p className="error-text" role="status">{job.error}</p>}
        <dl className="gpu-times"><div><dt>预约期限</dt><dd>{when(job.reservation_expires_at)}</dd></div>{job.lease_expires_at&&<div><dt>执行器租约期限</dt><dd>{when(job.lease_expires_at)}</dd></div>}{job.dispatch_deadline&&<div><dt>派发期限</dt><dd>{when(job.dispatch_deadline)}</dd></div>}{job.startup_deadline&&<div><dt>启动截止</dt><dd>{when(job.startup_deadline)}</dd></div>}{job.billing_deadline&&<div><dt>计费租约截止</dt><dd>{when(job.billing_deadline)}</dd></div>}{job.release_verified&&job.billable_started_at&&<div><dt>供应商确认计费开始</dt><dd>{when(job.billable_started_at)}</dd></div>}{job.release_verified&&typeof job.actual_total_fen==='number'&&Number.isSafeInteger(job.actual_total_fen)&&job.actual_total_fen>=0&&<div><dt>供应商确认总费用</dt><dd>{money(job.actual_total_fen)}</dd></div>}{job.stop_requested_at&&<div><dt>停止请求受理</dt><dd>{when(job.stop_requested_at)}</dd></div>}<div><dt>供应商释放</dt><dd>{job.release_verified&&job.released_at?`已核验 · ${when(job.released_at)}`:['CANCELED','EXPIRED','RESERVED','CLAIMED'].includes(job.status)?'未发生授权派发':'尚无已核验凭证'}</dd></div></dl>
        {timing&&<dl className="gpu-times" aria-label="核验计时明细">{timing.coldStart!==null&&<div><dt>供应商冷启动</dt><dd>{seconds(timing.coldStart)}</dd></div>}{timing.coldStart===null&&timing.billedStartup!==null&&<div><dt>计费开始至代码开始</dt><dd>{seconds(timing.billedStartup)}</dd></div>}{timing.execution!==null&&<div><dt>CUDA 代码执行时长</dt><dd>{seconds(timing.execution)}</dd></div>}{timing.teardown!==null&&<div><dt>代码结束至实际释放</dt><dd>{seconds(timing.teardown)}</dd></div>}{timing.billedTotal!==null&&<div><dt>供应商计费总时长</dt><dd>{seconds(timing.billedTotal)}</dd></div>}</dl>}
        {job.status==='SUCCEEDED'&&!proven&&<div className="banner warning" role="alert">任务状态与 GPU 验收证据不一致，当前不能视为验收通过。</div>}
        {proven&&<div className="gpu-evidence"><h3><ClipboardCheck size={18}/> 已核验 Modal GPU 结果</h3><p>实际设备：{proven.device} · 供应商已释放</p><pre aria-label="实际矩阵输出">{JSON.stringify(proven.matrix)}</pre></div>}
      </>}
    </section>
  </section>;
}
