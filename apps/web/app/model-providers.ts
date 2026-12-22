import type {Mode,Runtime} from './api-client';

export const modelModes = ['hopsapi','k1kn'] as const;
export type ModelMode = (typeof modelModes)[number];
export const isModelMode = (value:Mode):value is ModelMode => value==='hopsapi'||value==='k1kn';
export const modelLabel:Record<ModelMode,string> = {hopsapi:'HopsAPI',k1kn:'K1KN'};
export const modelFeePoints = 7;
export const modelMinimumBudget = 8;

export function modelOptions(runtime:Runtime|null){
  return modelModes.map(mode=>({mode,label:modelLabel[mode],available:runtime?.[`${mode}_available`]===true,model:runtime?.[`${mode}_model`]}));
}
