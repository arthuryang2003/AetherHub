export const ownMediaLimits={lineChars:96*1024,jpegBytes:64*1024,pcmBytes:3200,sampleRate:16000,canvasWidth:320,canvasHeight:180,textBytes:600,textCodePoints:120};
export const appSessionStates=['PENDING','STARTING','READY','STOPPED','FAILED'] as const;
export type AppSessionState=(typeof appSessionStates)[number];
export type AppSessionMedia = {type:'video'|'audio';generation:number;seq:number;data:string};
export type AppSessionRecord=AppSessionMedia|{type:'state';generation:number;status:AppSessionState};
export const appSessionTerminal=(state:AppSessionState)=>state==='STOPPED'||state==='FAILED';
export const appSessionTextBytes=(value:string)=>new TextEncoder().encode(value).length;
export const validAppSessionText=(value:string)=>!!value.trim()&&!/[\p{Cc}\p{Cs}]/u.test(value)&&Array.from(value).length<=ownMediaLimits.textCodePoints&&appSessionTextBytes(value)<=ownMediaLimits.textBytes;
const positive=(n:unknown)=>typeof n==='number'&&Number.isSafeInteger(n)&&n>0;
export function decodeAppSessionRecord(line:string):AppSessionRecord{
  if(!line||line.length>ownMediaLimits.lineChars)throw new Error('媒体记录超出长度限制。');
  const value=JSON.parse(line);
  if(!value||typeof value!=='object'||!positive(value.generation))throw new Error('无效的会话媒体代次。');
  if(value.type==='state'&&appSessionStates.includes(value.status))return value as AppSessionRecord;
  if((value.type==='video'||value.type==='audio')&&positive(value.seq)&&typeof value.data==='string'&&value.data.length>0&&value.data.length<=Math.ceil((value.type==='video'?ownMediaLimits.jpegBytes:ownMediaLimits.pcmBytes)/3)*4)return value as AppSessionMedia;
  throw new Error('媒体记录未通过会话协议检查。');
}
export function ownPcmSamples(data:Uint8Array):Float32Array<ArrayBuffer>{
  if(!data.length||data.length>ownMediaLimits.pcmBytes||data.length%2)throw new Error('PCM 不是有效的单声道采样块。');
  const out=new Float32Array(data.length/2),read=new DataView(data.buffer,data.byteOffset,data.byteLength);
  for(let i=0;i<out.length;i++)out[i]=read.getInt16(i*2,true)/32768;
  return out;
}
