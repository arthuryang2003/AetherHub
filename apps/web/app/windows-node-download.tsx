'use client';

import {Box,Download} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import {api,apiResponse,body,errorText} from './api-client';
import {bearerSession} from './browser-session';

const path='/node/downloads/windows';
const filename='aether-node-windows-amd64.exe';
const testerProfile='cuda-unsigned-test';
const testerPolicy='active-registered-opt-in-v1';
const testerFilename='aether-node-windows-amd64-cuda-unsigned-test.exe';
const digestPattern=/^[a-f0-9]{64}$/;
const limit=16*1024*1024;
export type WindowsRelease = {platform:'windows';arch:'amd64';version:string;url:string;sha256:string;size_bytes:number;terms_version:string;terms_sha256:string;manifest_sha256:string;profile:'base'|'cuda'|'cuda-unsigned-test';unsigned?:true;distribution_policy?:typeof testerPolicy};
export function verifiedWindowsRelease(value:unknown):WindowsRelease|null{
  if(!value||typeof value!=='object')return null;
  const r=value as WindowsRelease;
  if(r.platform!=='windows'||r.arch!=='amd64'||r.url!==`/api${path}`||typeof r.version!=='string'||!/^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$/.test(r.version)||!Number.isSafeInteger(r.size_bytes)||r.size_bytes<1||r.size_bytes>limit||(r.profile===testerProfile?(r.unsigned!==true||r.distribution_policy!==testerPolicy):((r.profile!=='base'&&r.profile!=='cuda')||r.unsigned!==undefined||r.distribution_policy!==undefined))||typeof r.sha256!=='string'||!digestPattern.test(r.sha256)||typeof r.terms_sha256!=='string'||!digestPattern.test(r.terms_sha256)||typeof r.manifest_sha256!=='string'||!digestPattern.test(r.manifest_sha256)||typeof r.terms_version!=='string'||!/^[a-z0-9][a-z0-9.-]{0,63}$/.test(r.terms_version))return null;
  return r;
}
export const windowsReleaseKey=(r:WindowsRelease)=>[r.version,r.sha256,r.terms_version,r.terms_sha256,r.manifest_sha256,r.profile,r.unsigned,r.distribution_policy,r.size_bytes].join(':');
const sha256=async (p:BufferSource)=>Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',p)), b=>b.toString(16).padStart(2,'0')).join('');

export function WindowsDownloadCard({release,signedIn,signIn}:{release?:WindowsRelease;signedIn:boolean;signIn:()=>void}){
  const [terms,setTerms]=useState(''),[accepted,setAccepted]=useState(false),[riskAccepted,setRiskAccepted]=useState(false),[busy,setBusy]=useState(false),[note,setNote]=useState('');
  const current=useRef<AbortController|null>(null), reviewedActor=useRef<string|undefined>(undefined);
  useEffect(()=>{
    const unsubscribe=bearerSession.watch(()=>{current.current?.abort();current.current=null;reviewedActor.current=undefined;setBusy(false);setTerms('');setAccepted(false);setRiskAccepted(false);});
    return ()=>{unsubscribe();current.current?.abort();};
  },[]);
  const isTester=release?.profile===testerProfile;
  const act=async(action:'review'|'save')=>{
    if(!release||!signedIn||current.current||!window.isSecureContext)return;
    if(action==='save'&&(!terms||!accepted||(isTester&&!riskAccepted)))return;
    const actor=bearerSession.take();
    if(!actor){setNote('请先登录后再审核安装协议。');return;}
    if(action==='save'&&reviewedActor.current!==actor){setTerms('');setAccepted(false);setRiskAccepted(false);setNote('登录状态已变更，请重新审核协议。');return;}
    const ctrl=new AbortController();current.current=ctrl;
    const sameActor=()=>!ctrl.signal.aborted&&bearerSession.take()===actor;
    setBusy(true);setNote('');
    try{
      if(action==='review'){
        setTerms('');setAccepted(false);setRiskAccepted(false);
        const data=await api<{release:unknown;terms:unknown}>(`${path}/terms`,{signal:ctrl.signal});
        const r=verifiedWindowsRelease(data.release);
        if(!r||windowsReleaseKey(r)!==windowsReleaseKey(release)||typeof data.terms!=='string')throw new Error('版本已变更，请刷新后重新审核。');
        const text=new TextEncoder().encode(data.terms);
        if(!text.length||text.length>32768||await sha256(text)!==r.terms_sha256)throw new Error('协议校验失败，未授权下载。');
        if(sameActor()){reviewedActor.current=actor;setTerms(data.terms);}
        return;
      }
      const consent=await apiResponse(`${path}/consent`,{...body({accepted:true,version:release.version,sha256:release.sha256,terms_version:release.terms_version,terms_sha256:release.terms_sha256,manifest_sha256:release.manifest_sha256,...(isTester?{unsigned_risk_accepted:true}:{})}),signal:ctrl.signal});
      if(consent.status!==204)throw new Error('未能确认该版本的下载授权，请刷新或重新登录。');
      if(!sameActor())throw new Error('登录状态已变更，请重新审核。');
      const response=await apiResponse(path,{signal:ctrl.signal});
      if(!response.ok||response.status!==200||response.headers.get('content-type')!=='application/octet-stream'||!response.body)throw new Error('服务器未提供本次授权的安装包。');
      const reader=response.body.getReader();
      const bytes=new Uint8Array(release.size_bytes);
      let size=0, done=false;
      try{
        for(;;){const result=await reader.read();if(result.done){done=true;break;}if(size+result.value.length>bytes.length)throw new Error('安装包大小不符。');bytes.set(result.value,size);size+=result.value.length;}
      }finally{if(!done)await reader.cancel().catch(()=>{});reader.releaseLock();}
      if(size!==bytes.length||await sha256(bytes)!==release.sha256)throw new Error('安装包校验失败，文件没有保存。');
      if(!sameActor())return;
      const link=document.createElement('a');
      link.href=URL.createObjectURL(new Blob([bytes],{type:'application/octet-stream'}));link.download=release.profile===testerProfile?testerFilename:filename;
      document.body.appendChild(link);link.click();link.remove();
      setTimeout(()=>URL.revokeObjectURL(link.href),30_000);
      setAccepted(false);setRiskAccepted(false);setNote(release.profile===testerProfile?'已核对 SHA-256。这不是发布者签名。系统或组织策略阻止时请停止；安装器仍需单独确认本机安装条款。':'已验证安装包完整性。请确认系统发布者签名，打开安装器后仍需单独确认本机安装条款。');
    }catch(error){if(!ctrl.signal.aborted){setAccepted(false);setRiskAccepted(false);setNote(errorText(error));}}
    finally{if(current.current===ctrl)current.current=null;if(!ctrl.signal.aborted)setBusy(false);}
  };
  return <article className="panel node-download">
    <div className="node-card-heading"><div className="app-icon"><Box size={19}/></div><div><h3>Windows x64</h3><p>图形安装程序 · 自有电脑算力</p></div></div>
    {!release?<p className="muted">尚未发布通过审核的 Windows 安装程序。</p>:<>
      <p>v{release.version} · {(release.size_bytes/1024/1024).toFixed(2)} MiB · {release.profile==='base'?'基础版（不含 GPU）':release.profile===testerProfile?'CUDA 未签名测试版（注册用户自愿参加）':'CUDA 版（需通过本机自检）'}</p>
      {release.profile===testerProfile&&<p role="note">此安装包没有 Authenticode 发布者签名。有效注册账号登录后可自行选择参加，无需管理员逐个批准。Windows SmartScreen 或组织策略阻止时请停止，勿关闭系统保护。</p>}
      <p>包 SHA-256：<code>{release.sha256}</code></p>
      {!signedIn?<button type="button" className="button primary" onClick={signIn}>登录后查看安装协议</button>:!terms?<button type="button" className="button outline" disabled={busy} onClick={()=>void act('review')}>查看此版本协议</button>:<>
        <p>协议版本：{release.terms_version}</p>
        <pre tabIndex={0} aria-label="安装协议全文" style={{maxHeight:260,overflow:'auto',whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{terms}</pre>
        <label><input type="checkbox" checked={accepted} disabled={busy} onChange={e=>setAccepted(e.target.checked)}/> 我已阅读并同意此版本协议，并确认我有权在目标地区和设备上安装。</label>
        {isTester&&<label><input type="checkbox" checked={riskAccepted} disabled={busy} onChange={e=>setRiskAccepted(e.target.checked)}/> 我另行确认未签名风险，并会遵守 SmartScreen 和设备管理策略；被阻止时停止安装。</label>}
        <div className="node-actions"><button type="button" className="button primary" disabled={!accepted||(isTester&&!riskAccepted)||busy} onClick={()=>void act('save')}><Download size={15}/> 同意并下载</button><button type="button" className="button outline" disabled={busy} onClick={()=>{setTerms('');setAccepted(false);setRiskAccepted(false);setNote('未提交新的授权，也未下载。');}}>暂不接受</button></div>
      </>}
      <p className="muted">不要关闭系统安全防护。基础版不包含音视频渲染；下载和配对不代表 GPU 已就绪。</p>
    </>}
    {note&&<p role="status">{note}</p>}
  </article>;
}
