import type {Runtime} from './api-client';

export const liveTrialRequest = Object.freeze({mode:'live-trial' as const,budget_points:0,consent:true,permissions:Object.freeze(['media'] as const)});
export function canStartLiveTrial(appId:string,runtime:Runtime|null){
  return appId==='digital-human'&&runtime?.first_party_live_trial_available===true;
}
