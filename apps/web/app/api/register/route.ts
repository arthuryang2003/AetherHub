import {open} from 'node:fs/promises';
import {isIP} from 'node:net';

export const runtime='nodejs';
const limit=4096;
const ipHeader='X-Aether-Client-IP';
const authHeader='X-Aether-Registration-Auth';
const privateHeaders={'Cache-Control':'no-store','X-Content-Type-Options':'nosniff'};
const deny=(status:number,code='registration_unavailable_or_invalid')=>Response.json({error:{code,message:'Registration could not be completed.'}},{status,headers:privateHeaders});

// The deployed Caddy listener is the only ingress to this Next server. It strips
// reserved inbound headers before setting the peer IP for this exact POST.
let trust:Promise<string|undefined>|undefined;
const readTrust=async()=>{
  const path=process.env.AETHER_PUBLIC_REGISTRATION_TRUST_FILE;
  if(process.env.NEXT_PUBLIC_PUBLIC_BEARER!=='1'||!path)return undefined;
  try{
    const file=await open(path,'r');
    try{
      const meta=await file.stat();if(!meta.isFile()||meta.size<64||meta.size>66)return undefined;
      const buf=Buffer.alloc(67),{bytesRead}=await file.read(buf,0,buf.length,0);
      if(bytesRead!==meta.size)return undefined;
      const raw=buf.subarray(0,bytesRead).toString('latin1');
      return /^([a-f0-9]{64})(?:\r\n|\n)?$/.exec(raw)?.[1];
    }finally{await file.close();}
  }catch{return undefined;}
};

async function boundedBody(request:Request){
  const size=request.headers.get('content-length');
  if(size!==null&&(!/^\d+$/.test(size)||Number(size)>limit))return null;
  if(!request.body)return new Uint8Array(0);
  const reader=request.body.getReader(),bytes=new Uint8Array(limit);let count=0;
  try{
    for(;;){
      const {value,done}=await reader.read();if(done)break;
      if(value.length>limit-count){void reader.cancel().catch(()=>{});return null;}
      bytes.set(value,count);count+=value.length;
    }
    return bytes.subarray(0,count);
  }finally{reader.releaseLock();}
}

export async function POST(request:Request){
  try{
    const origin=request.headers.get('origin'),kind=request.headers.get('content-type');
    if(!origin||!kind||!/^application\/json(?:\s*;\s*charset=utf-8)?$/i.test(kind))return deny(400);
    const input=await boundedBody(request);if(!input)return deny(413);
    const headers=new Headers({Origin:origin,'Content-Type':'application/json'});
    const peer=request.headers.get(ipHeader);
    const tag=peer&&isIP(peer)&&!peer.includes('%')?await(trust??=readTrust()):undefined;
    if(tag&&peer){headers.set(ipHeader,peer);headers.set(authHeader,tag);}
    const upstream=new URL('/api/register',process.env.CORE_URL||'http://127.0.0.1:8080');
    const signal=AbortSignal.any([request.signal,AbortSignal.timeout(12000)]);
    const answer=await fetch(upstream,{method:'POST',headers,body:input,signal,redirect:'error',cache:'no-store'});
    const output=new Headers(privateHeaders);output.set('Content-Type','application/json; charset=utf-8');
    const retry=answer.headers.get('retry-after');if(retry&&/^\d{1,5}$/.test(retry))output.set('Retry-After',retry);
    return new Response(answer.body,{status:answer.status,headers:output});
  }catch{return deny(502,'registration_temporarily_unavailable');}
}
