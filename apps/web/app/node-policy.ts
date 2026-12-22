export const nodeTaskKinds=['cpu-summary-v1','cpu-render-v1'] as const;
export type NodeTaskKind=(typeof nodeTaskKinds)[number];
export const nodeTaskCopy:Record<NodeTaskKind,{label:string;help:string}>={
  'cpu-summary-v1':{label:'本机文本摘要',help:'将这段文本发送到所选节点，由本机 CPU 提取要点。不是云端模型、翻译或自由对话。'},
  'cpu-render-v1':{label:'本机原创画面',help:'由节点 CPU 按平台固定参数生成原创示例 PNG。不上传图片素材，不使用 GPU。'},
};
export type NodeDownload={platform:'windows'|'linux';arch:'amd64';version:string;url:string;sha256:string;size_bytes:number};
export function verifyNodeRelease(entry:unknown):NodeDownload|null{
  if(!entry||typeof entry!=='object')return null;
  const artifact=entry as NodeDownload;
  if(artifact.platform!=='windows'||artifact.arch!=='amd64'||artifact.version!=='0.2.0')return null;
  if(artifact.url!==`/api/node/downloads/${artifact.platform}`)return null;
  if(typeof artifact.sha256!=='string'||!/^[A-Fa-f0-9]{64}$/.test(artifact.sha256)||!Number.isSafeInteger(artifact.size_bytes)||artifact.size_bytes<1||artifact.size_bytes>16*1024*1024)return null;
  return {...artifact,sha256:artifact.sha256.toLowerCase()};
}
export function nodeTimestamp(value:unknown):string|null{
  return typeof value==='string'&&Number.isFinite(Date.parse(value))?value:null;
}
export function nodeLiveTalkingReadiness({siteAvailable,snapshotVerified,platform,allowedPlatforms,status,lastSeen,capabilities,busy}:{
  siteAvailable:boolean;snapshotVerified:boolean;platform:'windows'|'linux';allowedPlatforms?:readonly string[];
  status:string;lastSeen?:string;capabilities?:readonly string[];busy?:boolean;
}){
  if(!siteAvailable)return 'site-disabled';
  if(!snapshotVerified)return 'unverified';
  if(!allowedPlatforms?.includes(platform))return 'platform-disabled';
  if(status.toLowerCase()!=='online'||!nodeTimestamp(lastSeen))return 'unavailable';
  if(!capabilities?.includes('livetalking-cuda-v1'))return 'unreported';
  if(busy===undefined)return 'unverified';
  return busy?'busy':'reported';
}
export function nodeUserCode(value:string){
  const input=value.trim();
  if(!/^[A-Za-z2-9]{5}-[A-Za-z2-9]{5}$/.test(input))return null;
  const code=input.toUpperCase();
  return /^[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$/.test(code)?code:null;
}
export function nodeTextBytes(value:string){return new TextEncoder().encode(value.trim()).length;}
export function nodeActiveTask(status:string){return status==='QUEUED'||status==='LEASED'||status==='RECONCILING';}
export function nodePngSource(encoded:unknown):string|null{
  if(typeof encoded!=='string'||encoded.length<48||encoded.length>Math.ceil(65536/3)*4||encoded.length%4!==0||!/^[A-Za-z0-9+/]+={0,2}$/.test(encoded))return null;
  try{
    const decoded=atob(encoded);
    if(decoded.length>65536||!decoded.startsWith('\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR'))return null;
    if(decoded.slice(16,24)!=='\x00\x00\x00\xa0\x00\x00\x00\x5a'||!decoded.endsWith('IEND\xaeB`\x82'))return null;
    return `data:image/png;base64,${encoded}`;
  }catch{return null;}
}
