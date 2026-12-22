export const gpuStatusLabels={RESERVED:'等待授权执行器',CLAIMED:'已独占领取',DISPATCHED:'已授权派发，待核验 GPU',RUNNING:'运行中，等待外部回执',STOPPING:'停止已请求，等待释放',CANCELED:'已取消',EXPIRED:'预约到期',SUCCEEDED:'完成并核验释放',STOPPED:'已停止并核验释放',RECONCILING:'待核对，不重试'} as const;
export type GpuStatus=keyof typeof gpuStatusLabels;
export type GpuJob={id:string;status:GpuStatus;created_at:string;updated_at:string;reservation_expires_at:string;lease_expires_at?:string;dispatch_deadline?:string;startup_deadline?:string;billing_deadline?:string;provision_started_at?:string;billable_started_at?:string;execution_started_at?:string;execution_finished_at?:string;quoted_total_fen?:number;actual_total_fen?:number;stop_requested_at?:string;released_at?:string;error?:string;release_verified:boolean;result?:{source:string;device:string;matrix:number[][]}};

export const canStopGpu=(job:GpuJob)=>!job.stop_requested_at&&['RESERVED','CLAIMED','DISPATCHED','RUNNING'].includes(job.status);
export const watchableGpu=(job:GpuJob)=>['RESERVED','CLAIMED','DISPATCHED','RUNNING','STOPPING','RECONCILING'].includes(job.status);
export const gpuMaxExecutionMs=30_000;
export const gpuMaxTotalFen=2000;

const elapsed=(start?:string,end?:string)=>{
  if(!start||!end)return null;
  const ms=Date.parse(end)-Date.parse(start);
  return Number.isFinite(ms)&&ms>=0?ms:null;
};
export function gpuEvidenceTimings(job:GpuJob){
  return {
    coldStart:elapsed(job.provision_started_at,job.execution_started_at),
    billedStartup:elapsed(job.billable_started_at,job.execution_started_at),
    execution:elapsed(job.execution_started_at,job.execution_finished_at),
    teardown:elapsed(job.execution_finished_at,job.released_at),
    billedTotal:elapsed(job.billable_started_at,job.released_at),
  };
}
export function verifiedGpuResult(job?:GpuJob){
  if(job?.status!=='SUCCEEDED'||job.release_verified!==true)return null;
  const timing=gpuEvidenceTimings(job);
  if(timing.execution===null||timing.execution>gpuMaxExecutionMs||timing.billedStartup===null||timing.teardown===null||timing.billedTotal===null)return null;
  if(typeof job.actual_total_fen!=='number'||!Number.isSafeInteger(job.actual_total_fen)||job.actual_total_fen<0||job.actual_total_fen>gpuMaxTotalFen)return null;
  const result=job.result;
  if(result?.source!=='modal-gpu'||typeof result.device!=='string'||!result.device.trim())return null;
  if(!Array.isArray(result.matrix)||result.matrix.length!==2)return null;
  const [a,b]=result.matrix;
  if(!Array.isArray(a)||!Array.isArray(b)||a.length!==2||b.length!==2||a[0]!==19||a[1]!==22||b[0]!==43||b[1]!==50)return null;
  return result;
}
