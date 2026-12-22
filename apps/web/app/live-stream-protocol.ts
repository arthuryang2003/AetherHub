export const mediaLimits={lineChars:32*1024,jpegBytes:20*1024,pcmBytes:3200,rate:16000,width:320,height:180,maxChunks:300};
const terminal=['STOPPING','STOPPED','RECONCILING','EXPIRED','FAILED','SUCCEEDED','CANCELED'];
export const terminalLiveState=(value:string)=>terminal.includes(value);
const stateValues=['PENDING','PREPARING','RUNNING',...terminal];
export function resetDecision(seen:number,received:number){
  if(received===0&&seen>0)return 'terminal';
  if(received<seen)return 'stale';
  return received===seen?'duplicate':'advance';
}
export type LiveRecord = {type:'reset'|'end';utterance:number} | {type:'state';status:string;execution_deadline?:string} | {type:'media';utterance:number;seq:number;jpeg:string;pcm:string;sample_rate:16000};
const saneInt=(value:unknown,min:number)=>typeof value==='number'&&Number.isSafeInteger(value)&&value>=min&&value<=10_000;
export function decodeLiveRecord(text:string):LiveRecord{
  if(!text||text.length>mediaLimits.lineChars)throw new Error('流媒体记录超过协议上限。');
  const item=JSON.parse(text);
  if(!item||typeof item!=='object')throw new Error('流媒体记录格式错误。');
  if(item.type==='state'&&stateValues.includes(item.status))return item;
  if((item.type==='reset'||item.type==='end')&&saneInt(item.utterance,0))return item;
  if(item.type==='media'&&saneInt(item.utterance,1)&&saneInt(item.seq,1)&&item.seq<=mediaLimits.maxChunks&&typeof item.jpeg==='string'&&typeof item.pcm==='string'&&item.sample_rate===mediaLimits.rate)return item;
  throw new Error('流媒体消息不符合协议。');
}

export function mediaBytes(data:string,limit:number,exact=false):Uint8Array<ArrayBuffer>{
  if(!data||data.length>Math.ceil(limit/3)*4||data.length%4!==0||!/^[A-Za-z0-9+/]+={0,2}$/.test(data))throw new Error('媒体块编码无效。');
  const decoded=atob(data);
  if(!decoded.length||decoded.length>limit||(exact&&decoded.length!==limit))throw new Error('媒体块长度无效。');
  return Uint8Array.from(decoded,c=>c.charCodeAt(0));
}

export function validateLiveJPEG(data:Uint8Array){
  if(data.length<16||data[0]!==255||data[1]!==216||data[data.length-2]!==255||data[data.length-1]!==217)return false;
  const sof=new Set([0xc0,0xc1,0xc2,0xc3,0xc5,0xc6,0xc7,0xc9,0xca,0xcb,0xcd,0xce,0xcf]);
  let p=2;
  while(p+8<data.length){
    if(data[p++]!==255)return false;
    while(data[p]===255)p++;
    const marker=data[p++];
    if(marker===0xda||marker===0xd9||p+2>data.length)return false;
    const size=data[p]*256+data[p+1];
    if(size<2||p+size>data.length)return false;
    if(sof.has(marker))return size>=8&&data[p+2]===8&&data[p+3]*256+data[p+4]===mediaLimits.height&&data[p+5]*256+data[p+6]===mediaLimits.width&&data[p+7]===3;
    p+=size;
  }
  return false;
}

export function pcmSamples(data:Uint8Array):Float32Array<ArrayBuffer>{
  if(data.length!==mediaLimits.pcmBytes)throw new Error('PCM 音频不是规定的 100 毫秒。');
  const view=new DataView(data.buffer,data.byteOffset,data.byteLength);
  const samples=new Float32Array(data.byteLength/2);
  for(let i=0;i<samples.length;i++)samples[i]=view.getInt16(i*2,true)/32768;
  return samples;
}

export function ndjsonFramer(lineLimit=mediaLimits.lineChars){
  let pending='';
  return (text:string):string[]=>{
    pending+=text;const messages=[];
    let newline:number;
    while((newline=pending.indexOf('\n'))>=0){
      const line=pending.slice(0,newline).replace(/\r$/,'');pending=pending.slice(newline+1);
      if(line.length>lineLimit)throw new Error('流媒体记录超出上限。');
      if(line.trim())messages.push(line);
    }
    if(pending.length>lineLimit)throw new Error('流媒体记录超出上限。');
    return messages;
  };
}
