export type ModelScope='personal'|'platform';
export type ModelReference={service_id:string;model_id:string};
export type ModelProviderKind='openai'|'deepseek'|'hops'|'k1kn'|'openai-compatible';
export type ModelEntry={id:string;model:string;name:string;enabled:boolean};
export type ModelService={id:string;name:string;provider_kind:ModelProviderKind;base_url:string;scope:ModelScope;credential_configured:boolean;revision:number;models:ModelEntry[];enabled:boolean};
export type ModelServiceListing={items:ModelService[];default?:ModelReference;available:boolean;transport_available:boolean;inference_available:boolean;platform_manage_available:boolean};
export type ModelServiceInput={name:string;provider_kind:ModelProviderKind;base_url?:string;api_key:string;enabled?:boolean};
export type ModelServicePatch=Partial<ModelServiceInput>&{revision:number};
export type ModelEntryInput={model:string;name:string;enabled?:boolean};
export type ModelEntryPatch=Partial<ModelEntryInput>&{revision:number};

const record=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==='object'&&!Array.isArray(v);
export const isServiceId=(v:unknown):v is string=>typeof v==='string'&&/^ms_[a-f0-9]{48}$/.test(v);
export const isModelId=(v:unknown):v is string=>typeof v==='string'&&/^mm_[a-f0-9]{48}$/.test(v);
const isRevision=(v:unknown):v is number=>typeof v==='number'&&Number.isSafeInteger(v)&&v>=1;
const boundedString=(v:unknown,max:number):v is string=>typeof v==='string'&&v.length>0&&v.length<=max&&!/[\u0000-\u001f\u007f]/u.test(v);
const knownKind=(v:unknown):v is ModelProviderKind=>v==='openai'||v==='deepseek'||v==='hops'||v==='k1kn'||v==='openai-compatible';
export const modelPresetBases={openai:'https://api.openai.com/v1',deepseek:'https://api.deepseek.com',hops:'https://hopsapi.com/v1',k1kn:'https://api.k1kn.com/openai/v1'} as const;
export function reviewedModelEndpoint(service:Pick<ModelService,'provider_kind'|'base_url'>){
  if(service.provider_kind==='openai-compatible')return null;
  const expected=modelPresetBases[service.provider_kind];
  return expected&&service.base_url===expected?expected:null;
}
export function usableCustomBase(value:string){
  if(value!==value.trim()||value.length>512||/[\s\\]/u.test(value))return false;
  try{const url=new URL(value);return url.protocol==='https:'&&!!url.hostname&&!url.username&&!url.password&&!url.search&&!url.hash&&!value.includes('?')&&!value.includes('#');}catch{return false;}
}
export function readModelService(value:unknown,scope:ModelScope):ModelService|null{
  if(!record(value)||!isServiceId(value.id)||!boundedString(value.name,256)||!knownKind(value.provider_kind)||value.scope!==scope||!isRevision(value.revision)||typeof value.credential_configured!=='boolean'||typeof value.enabled!=='boolean'||!Array.isArray(value.models)||value.models.length>128)return null;
  const models:ModelEntry[]=[];const seen=new Set<string>();
  for(const entry of value.models){
    if(!record(entry)||!isModelId(entry.id)||seen.has(entry.id)||!boundedString(entry.model,256)||!boundedString(entry.name,256)||typeof entry.enabled!=='boolean')return null;
    seen.add(entry.id);models.push({id:entry.id,model:entry.model,name:entry.name,enabled:entry.enabled});
  }
  const base_url=typeof value.base_url==='string'&&usableCustomBase(value.base_url)?value.base_url:'';
  if(value.provider_kind==='openai-compatible'&&!base_url&&scope==='personal')return null;
  return {id:value.id,name:value.name,provider_kind:value.provider_kind,base_url,scope,revision:value.revision,credential_configured:value.credential_configured,models,enabled:value.enabled};
}
export function readModelServiceListing(value:unknown,scope:ModelScope):ModelServiceListing{
  if(!record(value)||typeof value.available!=='boolean'||typeof value.transport_available!=='boolean'||!Array.isArray(value.items)||value.items.length>128)throw new Error('模型服务列表格式不正确。');
  const items:ModelService[]=[];const ids=new Set<string>();
  for(const raw of value.items){const item=readModelService(raw,scope);if(!item||ids.has(item.id))throw new Error('模型服务列表格式不正确。');items.push(item);ids.add(item.id);}
  const preferred=value.default;
  const matching=record(preferred)&&isServiceId(preferred.service_id)&&isModelId(preferred.model_id)&&items.some(service=>service.id===preferred.service_id&&service.enabled&&service.models.some(model=>model.id===preferred.model_id&&model.enabled));
  return {items:value.available?items:[],available:value.available,transport_available:value.available&&value.transport_available,inference_available:value.available&&value.inference_available===true,platform_manage_available:scope==='personal'&&value.platform_manage_available===true,...(matching&&value.available?{default:{service_id:preferred.service_id as string,model_id:preferred.model_id as string}}:{})};
}
export function canProbeModelService(list:ModelServiceListing|null,service:ModelService){
  return list?.available===true&&list.transport_available&&service.enabled&&service.credential_configured&&!!reviewedModelEndpoint(service);
}
export function readModelConnection(value:unknown){
  if(!record(value)||value.status!=='reachable'||typeof value.latency_ms!=='number'||!Number.isSafeInteger(value.latency_ms)||value.latency_ms<0||value.latency_ms>60000||!Array.isArray(value.models)||value.models.length>256||!value.models.every(entry=>boundedString(entry,256)))return null;
  return {latency_ms:value.latency_ms,models:[...new Set(value.models as string[])]};
}


export type ModelInferencePurpose='chat'|'copy'|'livetalking_text';
export type ModelInferenceReference=ModelReference&{scope:'personal';revision:number};
export type ModelInferenceTurn={role:'user'|'assistant';content:string};
export type ModelInferenceRequest={purpose:ModelInferencePurpose;model_service:ModelInferenceReference;consent:true;idempotency_key:string;messages:ModelInferenceTurn[]};
export type ModelInferenceTest={model_id:string;revision:number;consent:true;idempotency_key:string;text:string};
export type ModelUsage={input_tokens:number;output_tokens:number;total_tokens:number;source:'provider_reported'};
export type ModelInferenceResult={text:string;usage?:ModelUsage;wallet_points_charged:0};
export type ModelDispatchView={status:'pending'|'confirmed'|'unknown';usage?:ModelUsage;wallet_points_charged:0};
export type ModelUsageRecord=ModelUsage&{model_id:string;purpose:ModelInferencePurpose|'inference_test';reported_at:string;wallet_points_charged:0};

const enc=new TextEncoder();
export const modelTextBytes=(value:string)=>enc.encode(value).length;
export const validModelPrompt=(value:unknown):value is string=>typeof value==='string'&&!!value.trim()&&modelTextBytes(value)<=4000&&!value.includes('\0');
export const isModelInferenceId=(value:unknown):value is string=>typeof value==='string'&&/^mi_[a-f0-9]{48}$/.test(value);
const knownPurpose=(value:unknown):value is ModelInferencePurpose=>value==='chat'||value==='copy'||value==='livetalking_text';
export function validModelInference(req:ModelInferenceRequest){
  const ref=req?.model_service;
  if(!req||!ref||!knownPurpose(req.purpose)||ref.scope!=='personal'||!isServiceId(ref.service_id)||!isModelId(ref.model_id)||!isRevision(ref.revision)||req.consent!==true||!isModelInferenceId(req.idempotency_key)||!Array.isArray(req.messages))return false;
  const max=req.purpose==='chat'?9:1;
  return req.messages.length>0&&req.messages.length<=max&&req.messages.length%2===1&&req.messages.every((turn,index)=>turn&&turn.role===(index%2?'assistant':'user')&&validModelPrompt(turn.content))&&req.messages.reduce((sum,turn)=>sum+modelTextBytes(turn.content),0)<=12000;
}
export function validModelInferenceTest(req:ModelInferenceTest){
  return !!req&&isModelId(req.model_id)&&isRevision(req.revision)&&req.consent===true&&isModelInferenceId(req.idempotency_key)&&validModelPrompt(req.text);
}
const validCount=(value:unknown):value is number=>typeof value==='number'&&Number.isSafeInteger(value)&&value>=0;
function modelUsage(value:unknown):ModelUsage|undefined{
  if(!record(value)||value.source!=='provider_reported'||!validCount(value.input_tokens)||!validCount(value.output_tokens)||!validCount(value.total_tokens))return;
  return {input_tokens:value.input_tokens,output_tokens:value.output_tokens,total_tokens:value.total_tokens,source:'provider_reported'};
}
export function readModelInference(value:unknown):ModelInferenceResult|null{
  if(!record(value)||value.wallet_points_charged!==0||typeof value.text!=='string'||!value.text.trim()||value.text.includes('\0')||modelTextBytes(value.text)>64*1024)return null;
  const usage=modelUsage(value.usage);
  return {text:value.text,wallet_points_charged:0,...(usage?{usage}:{})};
}
export function readModelDispatch(value:unknown):ModelDispatchView|null{
  if(!record(value)||value.wallet_points_charged!==0||(value.status!=='pending'&&value.status!=='confirmed'&&value.status!=='unknown'))return null;
  const usage=value.status==='confirmed'?modelUsage(value.usage):undefined;
  return {status:value.status,wallet_points_charged:0,...(usage?{usage}:{})};
}
export function readModelUsage(value:unknown):ModelUsageRecord[]|null{
  if(!record(value)||!Array.isArray(value.items)||value.items.length>50)return null;
  const result:ModelUsageRecord[]=[];
  for(const item of value.items){
    if(!record(item)||!isModelId(item.model_id)||(!knownPurpose(item.purpose)&&item.purpose!=='inference_test')||typeof item.reported_at!=='string'||!Number.isFinite(Date.parse(item.reported_at))||item.wallet_points_charged!==0)return null;
    const usage=modelUsage(item);if(!usage)return null;
    result.push({...usage,model_id:item.model_id,purpose:item.purpose,reported_at:item.reported_at,wallet_points_charged:0});
  }
  return result;
}
