import {api,body,esc} from './api-client';
import type {NodeDownload,NodeTaskKind} from './node-policy';

export type NodeCapabilities={pairing_available:boolean;tasks_available:boolean;gpu_platforms?:('windows'|'linux')[];task_kinds?:NodeTaskKind[];downloads?:NodeDownload[];summary_max_bytes?:number;internal_test_only?:true};
export type PairedNode={id:string;name:string;platform:'windows'|'linux';arch:'amd64';version:string;status:'ONLINE'|'OFFLINE'|'PAUSED'|'REVOKED'|'EXPIRED'|Lowercase<'ONLINE'|'OFFLINE'|'PAUSED'|'REVOKED'|'EXPIRED'>;last_seen_at?:string;expires_at:string;busy?:boolean;capabilities?:(NodeTaskKind|'livetalking-cuda-v1'|'chat-history-v1')[]};
export type NodePairPreview=Pick<PairedNode,'name'|'platform'|'arch'|'version'|'expires_at'>;
export type NodeTask={id:string;node_id:string;kind:NodeTaskKind;status:'QUEUED'|'LEASED'|'SUCCEEDED'|'CANCELED'|'EXPIRED'|'RECONCILING'|'FAILED';created_at:string;expires_at:string;result?:{summary?:string;png?:string};error?:string};

const nodes='/nodes';
const item=(id:string)=>`${nodes}/${esc(id)}`;
const task=(node:string,id?:string)=>`${item(node)}/tasks${id?`/${esc(id)}`:''}`;
const mutation=(payload:unknown,key?:string)=>({...body(payload),signal:AbortSignal.timeout(12000),...(key?{headers:{'Idempotency-Key':key}}:{})});
export const nodeApi={
  downloads:(signal?:AbortSignal)=>api<{downloads:NodeDownload[]}>('/node/downloads',{signal}),
  capabilities:(signal?:AbortSignal)=>api<NodeCapabilities>(`${nodes}/capabilities`,{signal}),
  list:(signal?:AbortSignal)=>api<{items:PairedNode[]}>(nodes,{signal}),
  inspect:(user_code:string)=>api<NodePairPreview>(`${nodes}/pair/inspect`,mutation({user_code})),
  approve:(user_code:string)=>api<{status:'approved'}>(`${nodes}/pair/approve`,mutation({user_code})),
  cancelPair:(user_code:string)=>api<unknown>(`${nodes}/pair/cancel`,mutation({user_code})),
  revoke:(id:string)=>api<unknown>(`${item(id)}/revoke`,mutation({})),
  tasks:(id:string,signal?:AbortSignal)=>api<{items:NodeTask[]}>(task(id),{signal}),
  enqueue:(id:string,kind:NodeTaskKind,key:string,text?:string)=>api<NodeTask>(task(id),mutation(kind==='cpu-summary-v1'?{kind,text}:{kind},key)),
  cancelTask:(nodeId:string,id:string)=>api<NodeTask>(`${task(nodeId,id)}/cancel`,mutation({})),
};
