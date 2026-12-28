import {apiRoute} from './api-route';
import {emailCookieMode,publicBearerMode,publicWorkspace} from './auth-mode';
import {bearerSession} from './browser-session';
import {createCookieSession} from './cookie-session';
import {readChallenge,retryAfter} from './email-auth-policy';
export {bearerSession,emailCookieMode,publicBearerMode,publicWorkspace};

export type PointsPrecision = {unit:'point_minor';scale:100;balance_minor:number;available_minor:number;held_minor:number};
export type Session = {tenant_id:string;display_name:string;balance_cents?:number;available_cents?:number;balance_points?:number;available_points?:number;precision?:PointsPrecision;unit?:'points'|'cents';demo:boolean;expires_at?:string;new_account?:boolean};
export type Capabilities={demo_accounts_enabled:boolean;auth_mode?:'cookie'|'public-bearer'|'email-cookie';registration_available?:boolean;public_registration_available?:boolean;invite_required?:true;owned_gpu_available?:boolean};
export type App = {id:string;name:string;description:string;version:string;permissions:string[];kind:string;category?:string;price_cents_per_minute:number;platform_fee_cents?:number;minimum_budget_points?:number;platform_fee_points?:number;copy_fee_points?:number;price_points_per_minute?:number;box_compatible?:boolean;execution?:'user_node';capability?:string};
export type Runtime = {live_available:boolean;first_party_live_trial_available?:boolean;gpu_trial_available?:boolean;gpu_job_available?:boolean;k1kn_available?:boolean;k1kn_model?:string;hopsapi_available?:boolean;hopsapi_model?:string;demo_accounts_enabled?:boolean};
export type Provider = {id:string;available:boolean;reason?:string};
export type Result = {text:string;source:string};
export type Inputs = {product:string;script:string};
export type Instance = {id:string;app_id:string;version:string;name:string;config:Inputs;created_at:string;updated_at:string};
export type Mode = 'demo'|'live'|'live-trial'|'copy'|'hopsapi'|'k1kn';
export type Status = 'PENDING'|'PREPARING'|'RUNNING'|'STOPPING'|'STOPPED'|'SUCCEEDED'|'FAILED'|'RECONCILING'|'EXPIRED';
export type Run = {id:string;instance_id:string;app_id:string;version:string;mode:Mode;status:Status;budget_cents:number;spent_cents:number;budget_points?:number;spent_points?:number;unit?:'points'|'cents';permissions:string[];created_at:string;updated_at:string;error?:string;result?:Result;provider_model?:string;stop_requested_at?:string;released_at?:string;startup_deadline?:string;execution_deadline?:string;worker_release_reported_at?:string};
export type Log = {at:string;message:string};
export type Ledger = {run_id:string;type:'freeze'|'charge'|'release'|'credit';amount_cents:number;amount_points?:number;unit?:'points'|'cents';at:string};
export type LegacyRecommendation = {app_id:string;reason:string;prefill:{name:string;product:string;script:string}};
export type RecommendationCandidate = {app_id:string;reason:string;prefill:Partial<Inputs & {name:string}>};
export type Recommendation = {match:'exact'|'choices'|'none';candidates:RecommendationCandidate[]};
export type Analysis = {repo_url:string;license:string;allowed:boolean;duplicate:boolean;warnings:string[];agent_yaml:string;dockerfile:string;status:string};
export const STATUS_TEXT: Record<Status,string> = {PENDING:'排队中',PREPARING:'准备中',RUNNING:'运行中',STOPPING:'停止处理中',STOPPED:'已停止',SUCCEEDED:'已完成',FAILED:'失败',RECONCILING:'待核对',EXPIRED:'试用已到期'};
export const MODE_TEXT: Record<Mode,string> = {demo:'模拟运行',live:'实时 WebRTC','live-trial':'第一方 HTTPS 媒体试用',copy:'站内任务',hopsapi:'HopsAPI 模型',k1kn:'K1KN 模型'};
export const isFinal = (run: Run) => ['STOPPED','SUCCEEDED','FAILED','EXPIRED'].includes(run.status);
export const money = (cents?:number) => typeof cents==='number'&&Number.isFinite(cents)?`¥${(cents/100).toFixed(2)}`:'—';
export const points = (value?:number) => typeof value==='number'&&Number.isFinite(value)?`${value.toLocaleString('zh-CN',{maximumFractionDigits:0})} 点`:'—';
export const minorPoints = (minor?:number|null) => typeof minor==='number'&&Number.isSafeInteger(minor)?`${(minor/100).toLocaleString('zh-CN',{minimumFractionDigits:2,maximumFractionDigits:2})} 积分`:'—';
export const displayPoints = (integerPoints?:number, minor?:number|null) => typeof minor==='number'&&Number.isSafeInteger(minor)?minorPoints(minor):points(integerPoints);
export const units = (legacy?:number, integerPoints?:number, unit?:'points'|'cents') => unit==='points'?points(integerPoints):money(legacy);
export const permissionText = (permission:string) => ({media:'数字人语音与音视频媒体',search:'受控检索',filesystem:'应用实例文件',model:'将商品和写作要求发送至本次选定的外部模型服务'}[permission] || permission);
export const resultSource = (source:string) => ({k1kn:'K1KN 推理',hopsapi:'HopsAPI 模型推理',template:'本地模板',offline:'离线处理',local:'本地处理'}[source] || source);
export const when = (value:string) => new Date(value).toLocaleString('zh-CN', {hour12:false});
export const esc = encodeURIComponent;
export const errorText = (error:unknown) => error instanceof Error ? error.message : '请求失败，请稍后重试。';

export class ApiError extends Error {
  readonly status:number;readonly code?:string;readonly retryAfter?:number;
  constructor(message:string,status:number,code?:string,wait?:number){super(message);this.name='ApiError';this.status=status;this.code=code;this.retryAfter=wait;}
}
export async function apiResponse(path:string, options:RequestInit={}):Promise<Response> {
  if(!/^\/(?!\/)[^\\]*$/.test(path))throw new ApiError('无效的平台接口路径。',0);
  const route=apiRoute(path,options.method);
  if(route==='blocked')throw new ApiError('网页不能调用此设备接口。',0,'machine_route');
  const headers=new Headers(options.headers);
  if(options.body&&!headers.has('Content-Type'))headers.set('Content-Type','application/json');
  headers.delete('Authorization');
  for(const name of ['Node-Lease','Live-Lease','GPU-Lease'])headers.delete(name);
  if(emailCookieMode)return cookieResponse(path,route,headers,options);
  const login=path==='/session'&&options.method==='POST';
  const registration=path==='/register'&&options.method==='POST';
  const discovery=path==='/apps'||path==='/capabilities'||path==='/node/downloads'&&(!options.method||options.method==='GET');
  if(publicBearerMode && (!discovery||path==='/node/downloads') && typeof window!=='undefined' && window.location.protocol!=='https:')throw new ApiError('公网试用仅允许通过 HTTPS 登录和操作。',0);
  const anonymous=login||registration||discovery;
  const token=publicBearerMode&&!anonymous?bearerSession.take():undefined;
  if(publicBearerMode&&!anonymous&&!token)throw new ApiError('请先登录商户工作区。',401);
  if(token)headers.set('Authorization',`Bearer ${token}`);
  let response:Response;
  try{response=await fetch(`/api${path}`,{...options,headers,cache:'no-store',credentials:publicBearerMode?'omit':'same-origin',...(publicBearerMode?{redirect:'error' as const,mode:'same-origin' as const}:{})});}
  catch(error){if(error instanceof DOMException&&error.name==='AbortError')throw error;throw new ApiError('暂时无法连接平台，请检查服务是否已启动。',0);}
  if(token&&response.status===401)bearerSession.invalidate(token);
  return response;
}

// HttpOnly same-origin cookie: nothing to attach, and no credentials at all for anonymous catalogs.
async function cookieResponse(path:string,route:ReturnType<typeof apiRoute>,headers:Headers,options:RequestInit){
  if(route!=='public'&&typeof window!=='undefined'&&!window.isSecureContext)throw new ApiError('登录和操作需要通过 HTTPS 访问。',0);
  const privateRequest=route==='browser'&&path!=='/session'&&path!=='/session/refresh';
  const actor=privateRequest?cookieSession.actor():undefined;
  if(privateRequest&&!actor)throw new ApiError('请先登录。',401);
  const actorSignal=actor?cookieSession.requestSignal():undefined;
  const signal=actorSignal&&options.signal?AbortSignal.any([actorSignal,options.signal]):actorSignal??options.signal;
  let response:Response;
  try{response=await fetch(`/api${path}`,{...options,signal,headers,cache:'no-store',credentials:route==='public'?'omit':'same-origin',redirect:'error',mode:'same-origin'});}
  catch(error){if(error instanceof DOMException&&(error.name==='AbortError'||error.name==='TimeoutError'))throw error;throw new ApiError('暂时无法连接平台，请检查网络后重试。',0);}
  if(actor&&cookieSession.actor()!==actor)throw new DOMException('登录状态已变更。','AbortError');
  if(actor&&response.status===401)cookieSession.rejected(actor);
  return response;
}

export async function api<T>(path:string, options:RequestInit={}):Promise<T> {
  const response=await apiResponse(path,options);
  if (response.status===204) return undefined as T;
  let data: {error?:{code?:string;message?:string}} | undefined;
  try {data=await response.json();} catch { /* upstream returned a non-JSON error */ }
  if (!response.ok) {
    const messages:Record<string,string>={invalid_credentials:'账号或密码不正确。',budget_below_minimum:'预算不足以覆盖此运行方式所需的最低额度。',insufficient_balance:'可用余额不足，请降低预算或联系管理员。',hopsapi_unavailable:'HopsAPI 未配置，未发送外部请求。',k1kn_unavailable:'K1KN 未配置，未发送外部请求。',live_unavailable:'实时媒体引擎未配置或不可用。',first_party_live_trial_unavailable:'真实试用暂未开放，未创建任务或冻结点数。',invalid_hopsapi_input:'商品必填，提交给外部模型的输入需限制在 2,400 字节内。',invalid_k1kn_input:'商品必填，提交给外部模型的输入需限制在 2,400 字节内。',NO_ELIGIBLE_NODE:'没有符合要求的在线 GPU 节点。请下载、配对并在设备上运行节点客户端。',NODE_UNAVAILABLE:'指定节点不在线、已暂停或未通过 CUDA/语音自检。没有改派到其他设备。',NODE_BUSY:'节点正在处理另一个会话，没有把任务发到其他设备。',APP_SESSION_ACTIVE:'当前账号已有会话。请先查看或停止现有会话。',chat_provider_unavailable:'此模型服务尚未对当前账号开放，未发送此消息。',model_daily_limit:'当前模型 UTC 今日额度已用完；不会切换服务或重复发送。',chat_busy:'当前对话还有一条正在执行或待核对的消息。',live_trial_used:'唯一试用资格已使用。请查看运行记录；不会另开任务。',live_trial_not_running:'当前没有运行中的媒体流，未接受命令。',live_stream_unavailable:'该任务的流媒体不可重新接入，请查看运行状态。',trial_command_limit:'本次试用已达到命令上限。',idempotency_conflict:'相同任务请求不能使用不同配置。请刷新运行记录。',instance_in_use:'当前实例已有进行中的任务，请在运行记录中查看。'};
    throw new ApiError(messages[data?.error?.code||''] || (response.status===429?'请求过于频繁，请稍后重试。':undefined) || data?.error?.message || (response.status===401?(emailCookieMode?'请先登录。':'请先登录商户工作区。'):`平台请求失败（${response.status}）。`),response.status,data?.error?.code,retryAfter(response.headers.get('Retry-After')));
  }
  if (!data) throw new ApiError('平台返回了无效数据。',response.status);
  return data as T;
}
export const body = (payload:unknown, method='POST'):RequestInit => ({method,body:JSON.stringify(payload)});
export type LiveTrialStatus = {id:string;instance_id:string;mode:'live-trial';status:Status;created_at:string;startup_deadline?:string;execution_deadline?:string;stop_requested_at?:string;worker_release_reported_at?:string};
const trialRank:Partial<Record<Status,number>>={PENDING:0,PREPARING:1,RUNNING:2,STOPPING:3,RECONCILING:4,STOPPED:5,EXPIRED:5};
export function trialRun(view:LiveTrialStatus, version='', expectedId?:string):Run {
  if(!view||view.mode!=='live-trial'||!/^trial_[a-f0-9]{48}$/.test(view.id)||expectedId&&view.id!==expectedId||typeof view.instance_id!=='string'||!view.instance_id||!Object.hasOwn(trialRank,view.status)||!Number.isFinite(Date.parse(view.created_at)))throw new ApiError('平台返回了无效的真实试用状态。',0);
  return {...view,app_id:'digital-human',version,updated_at:new Date().toISOString(),budget_cents:0,spent_cents:0,budget_points:0,spent_points:0,unit:'points',permissions:['media']};
}
export function newerRun(previous:Run,next:Run):Run{
  if(previous.id!==next.id)return previous;
  if(previous.mode==='live-trial'&&next.mode==='live-trial'){
    if((trialRank[previous.status]??-1)>(trialRank[next.status]??-1)||isFinal(previous)&&previous.status!==next.status)return previous;
    if(Date.parse(previous.updated_at)>Date.parse(next.updated_at)&&previous.status===next.status)return previous;
    return {...next,version:next.version||previous.version,worker_release_reported_at:next.worker_release_reported_at||previous.worker_release_reported_at};
  }
  return Date.parse(previous.updated_at)>Date.parse(next.updated_at)?previous:next;
}
export async function stopRun(run:Run){
  const id=esc(run.id);
  if(run.mode==='live-trial')return trialRun(await api<LiveTrialStatus>(`/live-trial/${id}/stop`,body({})),run.version,run.id);
  return api<Run>(`/runs/${id}/stop`,body({}));
}
export function watchTrial(run:Run,accept:(value:Run)=>void,online:(value:boolean)=>void){
  const controller=new AbortController();
  let timer:ReturnType<typeof setTimeout>|undefined;
  const read=async()=>{
    try{
      const value=trialRun(await api<LiveTrialStatus>(`/live-trial/${esc(run.id)}`,{signal:controller.signal}),run.version,run.id);
      if(controller.signal.aborted)return;
      accept(value);online(true);
      if(isFinal(value))return;
      timer=setTimeout(()=>void read(),value.status==='RECONCILING'?5000:1000);
    }catch(error){
      if(controller.signal.aborted)return;
      online(false);
      if(error instanceof ApiError&&(error.status===401||error.status===403||error.status===404))return;
      timer=setTimeout(()=>void read(),3000);
    }
  };
  void read();
  return()=>{controller.abort();if(timer)clearTimeout(timer);};
}

export async function loginSession(username:string,password:string,signal?:AbortSignal):Promise<Session>{
  const {session_token:token,...session}=await api<Session&{session_token?:unknown}>('/session',{...body({username,password}),signal});
  if(!session.tenant_id||signal?.aborted)throw new ApiError('平台返回了无效会话。',0);
  if(publicBearerMode&&(!session.expires_at||!bearerSession.accept(token,session.expires_at)))throw new ApiError('公网会话响应无效，未登录。',0);
  if(!publicBearerMode&&token!==undefined)throw new ApiError('主站与 Core 的会话传输配置不一致。',0);
  return session;
}

const sessionChannel=()=>typeof window!=='undefined'&&emailCookieMode&&'BroadcastChannel' in window?new BroadcastChannel('aetherhub-session'):null;
let channel:BroadcastChannel|null=null;
export const cookieSession=createCookieSession({
  read:()=>api<unknown>('/session',{signal:AbortSignal.timeout(15000)}),
  renew:()=>api<unknown>('/session/refresh',{method:'POST',signal:AbortSignal.timeout(15000)}),
  end:()=>api<void>('/session',{method:'DELETE',signal:AbortSignal.timeout(15000)}),
  announce:()=>channel?.postMessage('changed'),
  visible:()=>document.visibilityState==='visible',
  async exclusive(task){
    if(navigator.locks)return await navigator.locks.request('aetherhub-session-refresh',{ifAvailable:true},async lock=>{
      if(!lock)return false;
      await task();
      return true;
    });
    await task();
    return true;
  },
});
/** Mount once per page: cross-tab signal, return to the tab, and back/forward cache. */
export function watchCookieSession(){
  channel=sessionChannel();
  if(channel)channel.onmessage=()=>void cookieSession.changedElsewhere();
  const shown=()=>{
    if(document.visibilityState==='visible')void cookieSession.check().then(()=>cookieSession.keep());
  };
  const online=()=>{if(document.visibilityState==='visible')void cookieSession.restore().then(()=>cookieSession.keep());};
  const restored=(event:PageTransitionEvent)=>{if(event.persisted)void cookieSession.changedElsewhere();};
  document.addEventListener('visibilitychange',shown);window.addEventListener('pageshow',restored);window.addEventListener('online',online);
  return()=>{channel?.close();channel=null;document.removeEventListener('visibilitychange',shown);window.removeEventListener('pageshow',restored);window.removeEventListener('online',online);};
}
/** Identity checks for multi-step private actions, without exposing how the session is carried. */
export const sessionActor=emailCookieMode?{
  take:()=>cookieSession.actor(),
  watch:(listener:()=>void)=>{let actor=cookieSession.actor();return cookieSession.subscribe(()=>{const next=cookieSession.actor();if(next===actor)return;actor=next;listener();});},
  confirm:async()=>{if(!await cookieSession.check())throw new ApiError('暂时无法确认登录状态，请稍后重试。',0);},
}:{take:()=>bearerSession.take(),watch:bearerSession.watch,confirm:async()=>{}};

export const emailAuth={
  async start(email:string,signal?:AbortSignal,invite_code?:string){
    const challenge=readChallenge(await api<unknown>('/auth/email/start',{...body({email,...(invite_code?{invite_code}:{})}),signal}),email);
    if(!challenge)throw new ApiError('平台返回了无效的验证码回执。',200);
    return challenge;
  },
  verify:({challenge_id,email,code,invite_code}:{challenge_id:string;email:string;code:string;invite_code?:string},signal?:AbortSignal)=>
    api<unknown>('/auth/email/verify',{...body({challenge_id,email,code,...(invite_code?{invite_code}:{})}),signal}),
};
