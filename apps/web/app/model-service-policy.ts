export type ModelScope='personal'|'platform';
export type ModelReference={service_id:string;model_id:string};
export type ModelProviderKind='openai'|'gemini'|'deepseek'|'hops'|'k1kn'|'openai-compatible';
export type ModelPricing={price_version:number;unit:'point_minor';input_minor_per_1k:number;output_minor_per_1k:number};
export type ModelQuota={daily_request_limit?:number;daily_budget_minor?:number};
export type ModelEntry={id:string;model:string;name:string;enabled:boolean;pricing?:ModelPricing;quota?:ModelQuota};
export type ModelService={id:string;name:string;provider_kind:ModelProviderKind;base_url:string;scope:ModelScope;credential_configured:boolean;revision:number;models:ModelEntry[];enabled:boolean};
export type ModelServiceListing={items:ModelService[];default?:ModelReference;available:boolean;transport_available:boolean;inference_available:boolean;platform_manage_available:boolean};
export type ModelServiceInput={name:string;provider_kind:ModelProviderKind;base_url?:string;api_key:string;enabled?:boolean};
export type ModelServicePatch=Partial<ModelServiceInput>&{revision:number};
export type ModelEntryInput={model:string;name:string;enabled?:boolean};
export type ModelEntryPatch=Partial<ModelEntryInput>&{revision:number};
export type PlatformModelPricingInput={revision:number;input_minor_per_1k:number;output_minor_per_1k:number;daily_request_limit?:number;daily_budget_minor?:number};
export type PlatformCatalogItem={scope:'platform';service_id:string;model_id:string;revision:number;provider_kind:ModelProviderKind;name:string;pricing:ModelPricing;quota?:ModelQuota};
export type PlatformCatalogListing={available:boolean;items:PlatformCatalogItem[]};

const record=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==='object'&&!Array.isArray(v);
export const isServiceId=(v:unknown):v is string=>typeof v==='string'&&/^ms_[a-f0-9]{48}$/.test(v);
export const isModelId=(v:unknown):v is string=>typeof v==='string'&&/^mm_[a-f0-9]{48}$/.test(v);
export const isAuthorizationId=(v:unknown):v is string=>typeof v==='string'&&/^ma_[a-f0-9]{48}$/.test(v);
const isRevision=(v:unknown):v is number=>typeof v==='number'&&Number.isSafeInteger(v)&&v>=1;
const nonNegativeInt=(v:unknown):v is number=>typeof v==='number'&&Number.isSafeInteger(v)&&v>=0;
const boundedString=(v:unknown,max:number):v is string=>typeof v==='string'&&v.length>0&&v.length<=max&&!/[\u0000-\u001f\u007f]/u.test(v);
const knownKind=(v:unknown):v is ModelProviderKind=>v==='openai'||v==='gemini'||v==='deepseek'||v==='hops'||v==='k1kn'||v==='openai-compatible';
export const modelPresetBases={
  openai:'https://api.openai.com/v1',
  gemini:'https://generativelanguage.googleapis.com/v1beta',
  deepseek:'https://api.deepseek.com',
  hops:'https://hopsapi.com/v1',
  k1kn:'https://api.k1kn.com/openai/v1',
} as const;
export function reviewedModelEndpoint(service:Pick<ModelService,'provider_kind'|'base_url'>){
  if(service.provider_kind==='openai-compatible')return null;
  const expected=modelPresetBases[service.provider_kind];
  return expected&&service.base_url===expected?expected:null;
}
export function usableCustomBase(value:string){
  if(value!==value.trim()||value.length>512||/[\s\\]/u.test(value))return false;
  try{const url=new URL(value);return url.protocol==='https:'&&!!url.hostname&&!url.username&&!url.password&&!url.search&&!url.hash&&!value.includes('?')&&!value.includes('#');}catch{return false;}
}
export function readModelPricing(value:unknown):ModelPricing|undefined{
  if(!record(value)||!isRevision(value.price_version)||value.unit!=='point_minor'||!nonNegativeInt(value.input_minor_per_1k)||!nonNegativeInt(value.output_minor_per_1k))return undefined;
  return {price_version:value.price_version,unit:'point_minor',input_minor_per_1k:value.input_minor_per_1k,output_minor_per_1k:value.output_minor_per_1k};
}
export function readModelQuota(value:unknown):ModelQuota|undefined{
  if(!record(value))return undefined;
  const daily_request_limit=nonNegativeInt(value.daily_request_limit)?value.daily_request_limit:undefined;
  const daily_budget_minor=nonNegativeInt(value.daily_budget_minor)?value.daily_budget_minor:undefined;
  if(daily_request_limit===undefined&&daily_budget_minor===undefined)return undefined;
  return {...(daily_request_limit!==undefined?{daily_request_limit}:{}),...(daily_budget_minor!==undefined?{daily_budget_minor}:{})};
}
export function readModelService(value:unknown,scope:ModelScope):ModelService|null{
  if(!record(value)||!isServiceId(value.id)||!boundedString(value.name,256)||!knownKind(value.provider_kind)||value.scope!==scope||!isRevision(value.revision)||typeof value.credential_configured!=='boolean'||typeof value.enabled!=='boolean'||!Array.isArray(value.models)||value.models.length>128)return null;
  const models:ModelEntry[]=[];const seen=new Set<string>();
  for(const entry of value.models){
    if(!record(entry)||!isModelId(entry.id)||seen.has(entry.id)||!boundedString(entry.model,256)||!boundedString(entry.name,256)||typeof entry.enabled!=='boolean')return null;
    seen.add(entry.id);
    const pricing=readModelPricing(entry.pricing);
    const quota=readModelQuota(entry.quota);
    models.push({id:entry.id,model:entry.model,name:entry.name,enabled:entry.enabled,...(pricing?{pricing}:{}),...(quota?{quota}:{})});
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
export function readPlatformCatalog(value:unknown):PlatformCatalogListing{
  if(!record(value)||typeof value.available!=='boolean'||!Array.isArray(value.items)||value.items.length>128)throw new Error('平台模型目录格式不正确。');
  if(!value.available)return {available:false,items:[]};
  const items:PlatformCatalogItem[]=[];const seen=new Set<string>();
  for(const raw of value.items){
    if(!record(raw)||raw.scope!=='platform'||!isServiceId(raw.service_id)||!isModelId(raw.model_id)||!isRevision(raw.revision)||!knownKind(raw.provider_kind)||!boundedString(raw.name,256))throw new Error('平台模型目录条目格式不正确。');
    const pricing=readModelPricing(raw.pricing);
    if(!pricing)throw new Error('平台模型缺少有效定价。');
    const key=`${raw.service_id}:${raw.model_id}`;
    if(seen.has(key))throw new Error('平台模型目录存在重复条目。');
    seen.add(key);
    const quota=readModelQuota(raw.quota);
    items.push({scope:'platform',service_id:raw.service_id,model_id:raw.model_id,revision:raw.revision,provider_kind:raw.provider_kind,name:raw.name,pricing,...(quota?{quota}:{})});
  }
  return {available:true,items};
}
export function canProbeModelService(list:ModelServiceListing|null,service:ModelService){
  return list?.available===true&&list.transport_available&&service.enabled&&service.credential_configured&&!!reviewedModelEndpoint(service);
}
export function readModelConnection(value:unknown){
  if(!record(value)||value.status!=='reachable'||typeof value.latency_ms!=='number'||!Number.isSafeInteger(value.latency_ms)||value.latency_ms<0||value.latency_ms>60000||!Array.isArray(value.models)||value.models.length>256||!value.models.every(entry=>boundedString(entry,256)))return null;
  return {latency_ms:value.latency_ms,models:[...new Set(value.models as string[])]};
}
export function estimateChargeMinor(pricing:ModelPricing,inputTokens:number,outputTokens:number){
  if(!nonNegativeInt(inputTokens)||!nonNegativeInt(outputTokens))return 0;
  const numerator=inputTokens*pricing.input_minor_per_1k+outputTokens*pricing.output_minor_per_1k;
  return numerator===0?0:Math.ceil(numerator/1000);
}
export const MODEL_MAX_DAILY_BUDGET_MINOR=1_000_000_000;
export function coreContextInputAllowance(messages:readonly ModelInferenceTurn[]){
  let estimate=64;
  for(const msg of messages)estimate+=modelTextBytes(msg.content)+16;
  return estimate;
}
export function minimumPlatformChargeMinor(pricing:ModelPricing,messages:readonly ModelInferenceTurn[]){
  return Math.max(1,estimateChargeMinor(pricing,coreContextInputAllowance(messages),1));
}
export function recommendedPlatformChargeMinor(pricing:ModelPricing,messages:readonly ModelInferenceTurn[],quota?:ModelQuota,outputAllowance=1024){
  const inputAllowance=messages.length?coreContextInputAllowance(messages):512;
  const minimum=messages.length?minimumPlatformChargeMinor(pricing,messages):1;
  const recommended=Math.max(minimum,estimateChargeMinor(pricing,inputAllowance,outputAllowance));
  const cap=quota?.daily_budget_minor&&quota.daily_budget_minor>0?quota.daily_budget_minor:MODEL_MAX_DAILY_BUDGET_MINOR;
  return Math.min(Math.max(1,recommended),cap);
}
export function formatMinorRate(minorPer1k:number){
  return `${(minorPer1k/100).toLocaleString('zh-CN',{minimumFractionDigits:2,maximumFractionDigits:2})} 积分/1K`;
}
export function formatMinorPoints(minor?:number|null){
  return typeof minor==='number'&&Number.isSafeInteger(minor)?`${(minor/100).toLocaleString('zh-CN',{minimumFractionDigits:2,maximumFractionDigits:2})} 积分`:'—';
}
export function formatDisplayPoints(integerPoints?:number,minor?:number|null){
  if(typeof minor==='number'&&Number.isSafeInteger(minor))return formatMinorPoints(minor);
  return typeof integerPoints==='number'&&Number.isFinite(integerPoints)?`${integerPoints.toLocaleString('zh-CN',{maximumFractionDigits:0})} 点`:'—';
}

export type ModelInferencePurpose='chat'|'copy'|'livetalking_text';
export type ModelInferenceReference=ModelReference&{scope:ModelScope;revision:number};
export type ModelInferenceTurn={role:'user'|'assistant';content:string};
export type ModelInferenceAuthorization={id:string;price_version?:number;max_charge_minor:number};
export type ModelAuthorizationRequest={conversation_id:string;model_service:ModelInferenceReference;consent:true;price_version?:number;max_charge_minor:number};
export type ModelAuthorizationReceipt={id:string;expires_at:string};
export type ModelInferenceRequest={
  purpose:ModelInferencePurpose;
  conversation_id?:string;
  model_service:ModelInferenceReference;
  consent:true;
  authorization?:ModelInferenceAuthorization;
  idempotency_key:string;
  messages:ModelInferenceTurn[];
};
export type ModelInferenceTest={model_id:string;revision:number;consent:true;idempotency_key:string;text:string};
export type ModelUsage={input_tokens:number;output_tokens:number;total_tokens:number;source:'provider_reported'};
export type ModelBillingStatus='pending'|'settled'|'pending_review'|'released';
export type ModelBilling={scope:'platform';status:ModelBillingStatus;unit:'point_minor';price_version:number;held_minor:number;charged_minor:number|null};
export type ModelInferenceResult={text:string;usage?:ModelUsage;wallet_points_charged?:0;billing?:ModelBilling};
export type ModelDispatchView={status:'pending'|'confirmed'|'unknown';usage?:ModelUsage;wallet_points_charged?:0;billing?:ModelBilling};
export type ModelUsageRecord=ModelUsage&{model_id:string;purpose:ModelInferencePurpose|'inference_test';reported_at:string;wallet_points_charged:0};

const enc=new TextEncoder();
export const modelTextBytes=(value:string)=>enc.encode(value).length;
export const MODEL_INFERENCE_TIMEOUT_MS=120000;
export const MODEL_CHAT_MESSAGE_MAX_BYTES=24*1024;
export const MODEL_CHAT_TOTAL_MAX_BYTES=60*1024;
export const validModelPrompt=(value:unknown):value is string=>typeof value==='string'&&!!value.trim()&&modelTextBytes(value)<=4000&&!value.includes('\0');
export const validModelChatTurn=(value:unknown):value is string=>typeof value==='string'&&!!value.trim()&&modelTextBytes(value)<=MODEL_CHAT_MESSAGE_MAX_BYTES&&!value.includes('\0');
export const isModelInferenceId=(value:unknown):value is string=>typeof value==='string'&&/^mi_[a-f0-9]{48}$/.test(value);
export const isConversationId=(value:unknown):value is string=>typeof value==='string'&&/^[\x21-\x7e]{1,128}$/.test(value);
const knownPurpose=(value:unknown):value is ModelInferencePurpose=>value==='chat'||value==='copy'||value==='livetalking_text';
export function validModelAuthorization(req:ModelAuthorizationRequest){
  const ref=req?.model_service;
  if(!req||!ref||!isConversationId(req.conversation_id)||(ref.scope!=='personal'&&ref.scope!=='platform')||!isServiceId(ref.service_id)||!isModelId(ref.model_id)||!isRevision(ref.revision)||req.consent!==true||!nonNegativeInt(req.max_charge_minor))return false;
  if(ref.scope==='platform')return isRevision(req.price_version)&&req.max_charge_minor>0;
  return req.price_version===undefined&&req.max_charge_minor===0;
}
export function readModelAuthorization(value:unknown):ModelAuthorizationReceipt|null{
  if(!record(value)||!isAuthorizationId(value.id)||typeof value.expires_at!=='string'||!Number.isFinite(Date.parse(value.expires_at)))return null;
  return {id:value.id,expires_at:value.expires_at};
}
export function validModelInference(req:ModelInferenceRequest){
  const ref=req?.model_service;
  if(!req||!ref||!knownPurpose(req.purpose)||(ref.scope!=='personal'&&ref.scope!=='platform')||!isServiceId(ref.service_id)||!isModelId(ref.model_id)||!isRevision(ref.revision)||req.consent!==true||!isModelInferenceId(req.idempotency_key)||!Array.isArray(req.messages))return false;
  if(ref.scope==='platform'){
    const auth=req.authorization;
    if(!isConversationId(req.conversation_id)||!auth||!isAuthorizationId(auth.id)||!isRevision(auth.price_version)||!nonNegativeInt(auth.max_charge_minor)||auth.max_charge_minor<=0)return false;
  }else if(req.authorization){
    if(!isConversationId(req.conversation_id)||!isAuthorizationId(req.authorization.id)||req.authorization.max_charge_minor!==0)return false;
  }
  const isChat=req.purpose==='chat';
  const max=isChat?9:1;
  const turnValid=isChat?validModelChatTurn:validModelPrompt;
  const maxTotal=isChat?MODEL_CHAT_TOTAL_MAX_BYTES:4000;
  return req.messages.length>0&&req.messages.length<=max&&req.messages.length%2===1&&req.messages.every((turn,index)=>turn&&turn.role===(index%2?'assistant':'user')&&turnValid(turn.content))&&req.messages.reduce((sum,turn)=>sum+modelTextBytes(turn.content),0)<=maxTotal;
}
export function validModelInferenceTest(req:ModelInferenceTest){
  return !!req&&isModelId(req.model_id)&&isRevision(req.revision)&&req.consent===true&&isModelInferenceId(req.idempotency_key)&&validModelPrompt(req.text);
}
const validCount=(value:unknown):value is number=>typeof value==='number'&&Number.isSafeInteger(value)&&value>=0;
function modelUsage(value:unknown):ModelUsage|undefined{
  if(!record(value)||value.source!=='provider_reported'||!validCount(value.input_tokens)||!validCount(value.output_tokens)||!validCount(value.total_tokens))return;
  return {input_tokens:value.input_tokens,output_tokens:value.output_tokens,total_tokens:value.total_tokens,source:'provider_reported'};
}
function readModelBilling(value:unknown):ModelBilling|undefined{
  if(!record(value)||value.scope!=='platform'||value.unit!=='point_minor'||!isRevision(value.price_version)||!nonNegativeInt(value.held_minor))return undefined;
  if(value.status!=='pending'&&value.status!=='settled'&&value.status!=='pending_review'&&value.status!=='released')return undefined;
  if(value.charged_minor!==null&&!nonNegativeInt(value.charged_minor))return undefined;
  return {scope:'platform',status:value.status,unit:'point_minor',price_version:value.price_version,held_minor:value.held_minor,charged_minor:value.charged_minor};
}
export function readModelInference(value:unknown):ModelInferenceResult|null{
  if(!record(value)||typeof value.text!=='string'||!value.text.trim()||value.text.includes('\0')||modelTextBytes(value.text)>64*1024)return null;
  const billing=readModelBilling(value.billing);
  const usage=modelUsage(value.usage);
  if(billing){
    return {text:value.text,billing,...(usage?{usage}:{})};
  }
  if(value.wallet_points_charged!==0)return null;
  return {text:value.text,wallet_points_charged:0,...(usage?{usage}:{})};
}
export function readModelDispatch(value:unknown):ModelDispatchView|null{
  if(!record(value)||(value.status!=='pending'&&value.status!=='confirmed'&&value.status!=='unknown'))return null;
  const billing=readModelBilling(value.billing);
  const usage=(value.status==='confirmed'||billing?.status==='settled')?modelUsage(value.usage):undefined;
  if(billing){
    return {status:value.status,billing,...(usage?{usage}:{})};
  }
  if(value.wallet_points_charged!==0)return null;
  return {status:value.status,wallet_points_charged:0,...(usage?{usage}:{})};
}
export function isUnknownInferenceStatus(status:number,code?:string){
  // Core returns 502 model_connection_failed only when pre-execution rejection is confirmed and any hold was released.
  if(status===502&&code==='model_connection_failed')return false;
  // 409 model_dispatch_used and 409 idempotency_conflict both require querying the original key read-only.
  if(status===409&&(code==='model_dispatch_used'||code==='idempotency_conflict'))return true;
  return status===0||(status>=200&&status<300)||status===408||status===499||code==='model_dispatch_used'||code==='idempotency_conflict'||code==='model_inference_outcome_unknown'||(status>=500&&!(status===503&&(code==='model_inference_unavailable'||code==='platform_model_unavailable')));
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
