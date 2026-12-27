import {api,ApiError,body,esc} from './api-client';
import {isModelInferenceId,isUnknownInferenceStatus,MODEL_INFERENCE_TIMEOUT_MS,readModelAuthorization,readModelDispatch,readModelInference,readModelServiceListing,readModelUsage,readPlatformCatalog,validModelAuthorization,validModelInference,validModelInferenceTest} from './model-service-policy';
import type {ModelAuthorizationRequest,ModelEntryInput,ModelEntryPatch,ModelReference,ModelScope,ModelServiceInput,ModelServicePatch,ModelInferenceRequest,ModelInferenceTest,PlatformModelPricingInput} from './model-service-policy';
export type {ModelAuthorizationReceipt,ModelAuthorizationRequest,ModelBilling,ModelBillingStatus,ModelEntry,ModelPricing,ModelQuota,ModelReference,ModelScope,ModelService,ModelServiceListing,ModelProviderKind,ModelInferenceAuthorization,ModelInferenceReference,ModelInferenceRequest,ModelInferenceResult,ModelInferenceTurn,ModelUsage,ModelUsageRecord,ModelDispatchView,PlatformCatalogItem,PlatformCatalogListing,PlatformModelPricingInput} from './model-service-policy';

const base=(scope:ModelScope)=>scope==='personal'?'/model-services':'/platform/model-services';
const item=(scope:ModelScope,id:string)=>`${base(scope)}/${esc(id)}`;
const models=(scope:ModelScope,id:string)=>`${item(scope,id)}/models`;
const model=(scope:ModelScope,id:string,modelId:string)=>`${models(scope,id)}/${esc(modelId)}`;
const request=(signal?:AbortSignal,timeout=15000)=>({signal:signal?AbortSignal.any([signal,AbortSignal.timeout(timeout)]):AbortSignal.timeout(timeout),redirect:'error' as const});
const json=(input:unknown,method:string,signal?:AbortSignal,timeout?:number)=>({...body(input,method),...request(signal,timeout)});
const remove=(revision?:number,signal?:AbortSignal)=>({method:'DELETE',...request(signal),...(revision===undefined?{}:{headers:{'If-Match':`"${revision}"`}})});
export function createModelInferenceId(){
  const millis=Date.now();if(!Number.isSafeInteger(millis)||millis<0||millis>0xffffffffffff||!globalThis.crypto?.getRandomValues)throw new Error('不能为本次请求安全分配编号。');
  const random=globalThis.crypto.getRandomValues(new Uint8Array(18));
  return `mi_${millis.toString(16).padStart(12,'0')}${Array.from(random,byte=>byte.toString(16).padStart(2,'0')).join('')}`;
}
export const isUnknownInference=(error:unknown)=>{
  if(!(error instanceof ApiError))return true;
  return isUnknownInferenceStatus(error.status,error.code);
};
export {MODEL_INFERENCE_TIMEOUT_MS};
const invalid=()=>new ApiError('模型请求参数不符合要求。',400,'invalid_model_inference_request');
async function inferenceResponse(path:string,input:ModelInferenceRequest|ModelInferenceTest,signal?:AbortSignal){
  const response=readModelInference(await api<unknown>(path,json(input,'POST',signal,MODEL_INFERENCE_TIMEOUT_MS)));
  if(!response)throw new ApiError('未收到可确认的模型响应。',502,'model_inference_outcome_unknown');
  return response;
}
export const modelServiceApi={
  list:async(scope:ModelScope,signal?:AbortSignal)=>readModelServiceListing(await api<unknown>(base(scope),request(signal)),scope),
  platformCatalog:async(signal?:AbortSignal)=>{
    try{
      return readPlatformCatalog(await api<unknown>('/platform/model-catalog',request(signal)));
    }catch(error){
      if(error instanceof ApiError&&[404,405,501].includes(error.status))return {available:false,items:[]};
      throw error;
    }
  },
  create:(scope:ModelScope,value:ModelServiceInput,signal?:AbortSignal)=>api<unknown>(base(scope),json(value,'POST',signal)),
  patch:(scope:ModelScope,id:string,value:ModelServicePatch,signal?:AbortSignal)=>api<unknown>(item(scope,id),json(value,'PATCH',signal)),
  remove:(scope:ModelScope,id:string,revision:number,signal?:AbortSignal)=>api<void>(item(scope,id),remove(revision,signal)),
  createModel:(scope:ModelScope,id:string,value:ModelEntryInput&{revision:number},signal?:AbortSignal)=>api<unknown>(models(scope,id),json(value,'POST',signal)),
  patchModel:(scope:ModelScope,id:string,modelId:string,value:ModelEntryPatch,signal?:AbortSignal)=>api<unknown>(model(scope,id,modelId),json(value,'PATCH',signal)),
  setPlatformPricing:(id:string,modelId:string,value:PlatformModelPricingInput,signal?:AbortSignal)=>api<unknown>(`${model('platform',id,modelId)}/pricing`,json(value,'PUT',signal)),
  removeModel:(scope:ModelScope,id:string,modelId:string,revision:number,signal?:AbortSignal)=>api<void>(model(scope,id,modelId),remove(revision,signal)),
  setDefault:(scope:ModelScope,value:ModelReference,signal?:AbortSignal)=>api<unknown>(`${base(scope)}/default`,json(value,'PUT',signal)),
  clearDefault:(scope:ModelScope,signal?:AbortSignal)=>api<void>(`${base(scope)}/default`,remove(undefined,signal)),
  // Metadata requests never include prompts; no inference unless the caller requests it explicitly.
  connection:(scope:ModelScope,id:string,revision:number,signal?:AbortSignal)=>api<unknown>(`${item(scope,id)}/connection`,json({revision,consent:true},'POST',signal,30000)),
  discoverModels:(scope:ModelScope,id:string,revision:number,signal?:AbortSignal)=>api<unknown>(`${models(scope,id)}/refresh`,json({revision,consent:true},'POST',signal,30000)),
  usage:async(scope:ModelScope,id:string,signal?:AbortSignal)=>{
    const items=readModelUsage(await api<unknown>(`${item(scope,id)}/usage`,request(signal)));
    if(!items)throw new Error('未收到可核对的用量记录。');return {items};
  },
  test:async(id:string,input:ModelInferenceTest,signal?:AbortSignal)=>{
    if(!validModelInferenceTest(input))throw invalid();
    return inferenceResponse(`${item('personal',id)}/test`,{model_id:input.model_id,revision:input.revision,consent:true,idempotency_key:input.idempotency_key,text:input.text},signal);
  },
  createAuthorization:async(input:ModelAuthorizationRequest,signal?:AbortSignal)=>{
    if(!validModelAuthorization(input))throw invalid();
    const receipt=readModelAuthorization(await api<unknown>('/model-inference/authorizations',json(input,'POST',signal,15000)));
    if(!receipt)throw new ApiError('未收到有效的模型授权回执。',502,'model_authorization_required');
    return receipt;
  },
  infer:async(input:ModelInferenceRequest,signal?:AbortSignal)=>{
    if(!validModelInference(input))throw invalid();
    const ref=input.model_service;
    const payload:ModelInferenceRequest={
      purpose:input.purpose,
      ...(input.conversation_id?{conversation_id:input.conversation_id}:{}),
      model_service:{scope:ref.scope,service_id:ref.service_id,model_id:ref.model_id,revision:ref.revision},
      messages:input.messages.map(turn=>({role:turn.role,content:turn.content})),
      consent:true,
      ...(input.authorization?{authorization:input.authorization}:{}),
      idempotency_key:input.idempotency_key,
    };
    return inferenceResponse('/model-inference',payload,signal);
  },
  inferenceStatus:async(id:string,signal?:AbortSignal)=>{
    if(!isModelInferenceId(id))throw invalid();
    const view=readModelDispatch(await api<unknown>(`/model-inference/${esc(id)}`,request(signal)));
    if(!view)throw new Error('未收到可核对的请求状态。');return view;
  },
};
