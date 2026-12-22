import {api,body,esc} from './api-client';
import type {Status} from './api-client';
import type {ChatProviderId} from './chat-policy';

export type ChatSummary={id:string;title:string;created_at:string;updated_at:string};
export type ChatMessage={id:string;role:'user'|'assistant';text:string;created_at:string;run_id:string;status?:Status;error?:string;provider?:ChatProviderId;budget_points?:number;spent_points?:number};
export type ChatConversation=ChatSummary&{messages:ChatMessage[]};

const path='/chat/conversations';
const detail=(id:string)=>`${path}/${esc(id)}`;
export const chatApi={
  list:(signal?:AbortSignal)=>api<{items:ChatSummary[]}>(path,{signal}),
  get:(id:string,signal?:AbortSignal)=>api<ChatConversation>(detail(id),{signal}),
  create:(key:string)=>api<ChatSummary>(path,{...body({}),headers:{'Idempotency-Key':key},signal:AbortSignal.timeout(15000)}),
  remove:(id:string)=>api<void>(detail(id),{method:'DELETE',signal:AbortSignal.timeout(15000)}),
  // Existing persisted conversation routes only. Personal BYOK uses the common inference client.
};
