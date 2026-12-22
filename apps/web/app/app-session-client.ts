import {api,apiResponse,body,esc} from './api-client';
import type {AppSessionState} from './app-session-protocol';

export type AppSessionView={id:string;app_id:'livetalking';execution:'user_node';node_id:string;status:AppSessionState;generation:number;reason?:string;release:'not_claimed'|'pending'|'confirmed'|'unconfirmed'};
const app='/apps/livetalking/sessions';
const detail=(id:string)=>`/app-sessions/${esc(id)}`;
const mutation=(value:unknown,key?:string)=>({...body(value),signal:AbortSignal.timeout(12000),...(key?{headers:{'Idempotency-Key':key}}:{})});
export const appSessionApi={
  create:(key:string,node_id?:string)=>api<AppSessionView>(app,mutation(node_id?{node_id}:{},key)),
  list:(signal?:AbortSignal)=>api<{sessions:AppSessionView[]}>(app,{signal}),
  get:(id:string,signal?:AbortSignal)=>api<AppSessionView>(detail(id),{signal}),
  stop:(id:string)=>api<AppSessionView>(`${detail(id)}/stop`,mutation({})),
  stream:(id:string,signal:AbortSignal)=>apiResponse(`${detail(id)}/stream`,{signal,redirect:'error',mode:'same-origin',headers:{Accept:'application/x-ndjson'}}),
  control:(id:string,kind:'speak'|'interrupt',text:string,signal:AbortSignal)=>api<AppSessionView>(`${detail(id)}/${kind}`,{...body(kind==='speak'?{text}:{}),signal,mode:'same-origin',redirect:'error'}),
};
