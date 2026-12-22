export type ChatProviderId='hopsapi'|'k1kn';
export type ChatProvider={id:ChatProviderId;available:boolean;model?:string;daily_limit?:number;used_today?:number;remaining_today?:number};
export type ChatCapabilities={providers:ChatProvider[];budget_points:number;success_points:number;unit:'points'};
export const chatProviderLabel:Record<ChatProviderId,string>={hopsapi:'HopsAPI',k1kn:'K1KN'};
export const chatTextLimit=4000;
export type ChatTurnPair={question:string;answer:string};
export function buildChatModelTurns(draft:string,pairs:readonly ChatTurnPair[]){
  const content=draft.trim(),encoder=new TextEncoder(),size=(value:string)=>encoder.encode(value).length;
  let bytes=size(content);
  if(!content||bytes>chatTextLimit)return [];
  const recent:ChatTurnPair[]=[];
  for(let i=pairs.length-1;i>=0&&recent.length<4;i--){
    const pair=pairs[i],queryBytes=size(pair.question),answerBytes=size(pair.answer);
    if(!queryBytes||!answerBytes||queryBytes>chatTextLimit||answerBytes>chatTextLimit||bytes+queryBytes+answerBytes>12000)break;
    recent.unshift(pair);bytes+=queryBytes+answerBytes;
  }
  return [...recent.flatMap(pair=>[{role:'user' as const,content:pair.question},{role:'assistant' as const,content:pair.answer}]),{role:'user' as const,content}];
}
export function chatTextBytes(value:string){return new TextEncoder().encode(value.trim()).length;}
export function chatProviderCanSend(provider?:ChatProvider){return provider?.available===true&&!(typeof provider.remaining_today==='number'&&provider.remaining_today<=0);}
export function chatContainsAck(messages:readonly {role:string;run_id:string}[],runId?:string){
  return !!runId&&messages.some(message=>message.role==='user'&&message.run_id===runId);
}
export function chatStatusIsPending(status?:string){return status==='PENDING'||status==='PREPARING'||status==='RUNNING'||status==='STOPPING';}
export function chatEnterSends(event:{key:string;shiftKey:boolean;altKey:boolean;ctrlKey:boolean;metaKey:boolean;isComposing:boolean;keyCode:number},composing:boolean){
  return event.key==='Enter'&&!event.shiftKey&&!event.altKey&&!event.ctrlKey&&!event.metaKey&&!event.isComposing&&event.keyCode!==229&&!composing;
}
