import type {PointsPrecision,Session} from './api-client';

// Session state for the email-cookie mode. The credential is an HttpOnly cookie this code can never
// read, so every decision comes from Core's answers; tabs exchange only a "please re-check" signal.
export type SessionPhase='restoring'|'guest'|'signed-in'|'unavailable';
export type SessionEnd='expired'|'signed-out'|'switched';
export type SessionState={phase:SessionPhase;session:Session|null;actor?:string;ended?:SessionEnd};
type Timer=ReturnType<typeof setTimeout>;
export type SessionPorts={
  read:()=>Promise<unknown>;renew:()=>Promise<unknown>;end:()=>Promise<unknown>;
  announce?:()=>void;
  /** Runs the task in at most one tab. Resolves false when another tab holds it. */
  exclusive?:(task:()=>Promise<void>)=>Promise<boolean>;
  visible?:()=>boolean;now?:()=>number;later?:(task:()=>void,ms:number)=>Timer;cancel?:(timer:Timer)=>void;
};
const HOUR=3_600_000;
/** Core slides the session seven days ahead; renewing once six remain means about one write per day. */
export const RENEW_WHEN_LEFT=6*24*HOUR;
export const RENEW_GAP=HOUR;
const MAX_TIMER=12*HOUR;
const status=(error:unknown)=>error&&typeof error==='object'&&'status' in error?(error as {status?:unknown}).status:undefined;
const points=(value:unknown):value is number=>typeof value==='number'&&Number.isSafeInteger(value)&&value>=0;

function readPointsPrecision(value:unknown):PointsPrecision|undefined{
  if(!value||typeof value!=='object'||Array.isArray(value))return undefined;
  const p=value as Record<string,unknown>;
  if(p.unit!=='point_minor'||p.scale!==100||!points(p.balance_minor)||!points(p.available_minor)||!points(p.held_minor))return undefined;
  return {unit:'point_minor',scale:100,balance_minor:p.balance_minor,available_minor:p.available_minor,held_minor:p.held_minor};
}

export function readEmailSession(value:unknown):Session{
  const v=value as Record<string,unknown>|null;
  if(!v||typeof v!=='object'||'session_token' in v||'token' in v||typeof v.tenant_id!=='string'||!v.tenant_id||v.tenant_id.length>128||
    typeof v.display_name!=='string'||!points(v.balance_points)||!points(v.available_points)||v.unit!=='points'||v.demo!==false||
    typeof v.expires_at!=='string'||!/^\d{4}-\d\d-\d\dT/.test(v.expires_at)||!Number.isFinite(Date.parse(v.expires_at)))throw new Error('平台返回了无效会话。');
  const precision=readPointsPrecision(v.precision);
  return {tenant_id:v.tenant_id,display_name:v.display_name,balance_points:v.balance_points,available_points:v.available_points,...(precision?{precision}:{}),unit:'points',demo:false,expires_at:v.expires_at,...(typeof v.new_account==='boolean'?{new_account:v.new_account}:{})};
}

export function createCookieSession(ports:SessionPorts){
  const now=ports.now||Date.now,later=ports.later||((task,ms)=>setTimeout(task,ms)),cancel=ports.cancel||clearTimeout;
  const visible=ports.visible||(()=>true);
  let state:SessionState={phase:'restoring',session:null};
  let serial=0,actors=0,timer:Timer|undefined,lastRenew=-Infinity,capped=false,renewing:Promise<void>|undefined;
  let requests:AbortController|undefined;
  const listeners=new Set<()=>void>();
  const publish=(next:SessionState)=>{
    const previousActor=state.actor;
    state=next;
    if(previousActor!==next.actor){
      requests?.abort();
      requests=next.actor?new AbortController():undefined;
    }
    schedule();
    for(const listener of [...listeners])listener();
  };
  const expiry=()=>Date.parse(state.session?.expires_at||'');
  function schedule(){
    if(timer!==undefined){cancel(timer);timer=undefined;}
    if(state.phase!=='signed-in')return;
    const left=expiry()-now();
    const wait=left<=0?HOUR:capped?left:left>RENEW_WHEN_LEFT?left-RENEW_WHEN_LEFT:Math.min(left,Math.max(0,lastRenew+RENEW_GAP-now()));
    timer=later(()=>{timer=undefined;if(visible())void keep();},Math.min(MAX_TIMER,wait));
  }
  const adopt=(session:Session,ended?:SessionEnd)=>{capped=false;lastRenew=-Infinity;publish({phase:'signed-in',session,actor:`${++actors}:${session.tenant_id}`,...(ended?{ended}:{})});};
  // Same account: keep the actor, so consumers (including live media) are not torn down.
  const receive=(session:Session)=>{
    if(state.phase==='signed-in'&&state.session?.tenant_id===session.tenant_id)publish({...state,session});
    else adopt(session,state.phase==='signed-in'?'switched':undefined);
  };
  const close=(ended?:SessionEnd,phase:SessionPhase='guest')=>publish({phase,session:null,...(ended?{ended}:{})});
  /** Asks Core who is signed in. strict: private data must not stay open if Core cannot confirm. */
  async function check(strict=false,ended:SessionEnd='expired'):Promise<boolean>{
    const mine=++serial;
    try{const session=readEmailSession(await ports.read());if(mine!==serial)return false;receive(session);return true;}
    catch(error){
      if(mine!==serial)return false;
      if(status(error)===401)close(state.phase==='signed-in'?ended:state.ended);
      else if(strict||state.phase!=='signed-in'||expiry()<=now())close(undefined,'unavailable');
      else schedule();
      return false;
    }
  }
  function renew(){
    if(renewing)return renewing;
    lastRenew=now();
    const task=async()=>{
      const mine=++serial,actor=state.actor;
      try{
        const seen=readEmailSession(await ports.read());
        if(mine!==serial||state.actor!==actor)return;
        receive(seen);
        if(state.actor!==actor||Date.parse(seen.expires_at!)-now()>RENEW_WHEN_LEFT)return;
        const next=readEmailSession(await ports.renew());
        if(mine!==serial||state.actor!==actor)return;
        // No extension means the absolute limit is reached: stop asking and wait for the end.
        capped=Date.parse(next.expires_at!)-Date.parse(seen.expires_at!)<60_000;
        receive(next);
      }catch(error){
        if(mine!==serial||state.actor!==actor)return;
        if(status(error)===401)close('expired');else schedule();
      }
    };
    renewing=(async()=>{
      const ran=ports.exclusive?await ports.exclusive(task):(await task(),true);
      if(!ran)schedule();
    })().catch(()=>schedule()).finally(()=>{renewing=undefined;});
    return renewing;
  }
  async function keep(){
    if(state.phase!=='signed-in')return;
    const left=expiry()-now();
    if(left<=0)await check(true);
    else if(!capped&&left<=RENEW_WHEN_LEFT&&now()-lastRenew>=RENEW_GAP)await renew();
    else schedule();
  }
  return {
    snapshot:()=>state,
    subscribe(listener:()=>void){listeners.add(listener);return()=>{listeners.delete(listener);};},
    /** Opaque, in-memory name of this sign-in. Not a credential. */
    actor:()=>state.actor,
    requestSignal:()=>requests?.signal,
    restore:()=>{if(state.phase!=='signed-in')publish({phase:'restoring',session:null,ended:state.ended});return check();},
    check:()=>check(),keep,
    accept(value:unknown){const session=readEmailSession(value);serial++;adopt(session);ports.announce?.();return session;},
    async signOut(){
      try{await ports.end();}catch(error){if(status(error)!==401)throw error;}
      serial++;close('signed-out');ports.announce?.();
    },
    /** A private request answered 401. Late answers from an earlier sign-in are ignored. */
    rejected(actor:string){if(state.phase==='signed-in'&&state.actor===actor)void check(true);},
    /** Another tab signed in or out, or this page came back from the back/forward cache. */
    changedElsewhere:()=>{
      close(state.phase==='signed-in'?'switched':state.ended,'restoring');
      return check(true,'signed-out');
    },
  };
}
export type CookieSession=ReturnType<typeof createCookieSession>;
