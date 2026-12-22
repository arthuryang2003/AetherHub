'use client';

import {ArrowLeft,ArrowRight,Shield} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import type {FormEvent} from 'react';
import {ApiError,api,body} from './api-client';
import {registrationFields} from './registration-policy';

export function AccountRegistration({selfSignup,inviteEnabled,back,success,busyChanged}:{selfSignup:boolean;inviteEnabled:boolean;back:()=>void;success:(username:string)=>void;busyChanged:(value:boolean)=>void}){
  const [username,setUsername]=useState(''),[password,setPassword]=useState(''),[confirm,setConfirm]=useState(''),[invite,setInvite]=useState('');
  const [submitting,setSubmitting]=useState(false),[problem,setProblem]=useState('');
  const request=useRef<AbortController|null>(null);
  useEffect(()=>()=>request.current?.abort(),[]);
  const submit=async(event:FormEvent)=>{
    event.preventDefault();if(request.current)return;
    const fields=registrationFields({username,password,confirm,invite},selfSignup);
    if(!fields){setProblem(selfSignup?'请核对账号、密码和确认密码。如果填了邀请码，请核对后再提交。':'请检查账号格式、密码长度与确认、邀请码。');return;}
    const controller=new AbortController();request.current=controller;setProblem('');setSubmitting(true);busyChanged(true);
    const timeout=setTimeout(()=>controller.abort('timeout'),15000);
    try{
      const response=await api<{registered:true}>('/register',{...body(fields),signal:controller.signal});
      if(response.registered!==true)throw new Error('注册回执无法核对。');
      if(!controller.signal.aborted){setPassword('');setConfirm('');setInvite('');success(fields.username);}
    }catch(error){
      if(!controller.signal.aborted||controller.signal.reason==='timeout'){
        const status=error instanceof ApiError?error.status:0;
        setPassword('');setConfirm('');setInvite('');
        setProblem(status===429?'尝试次数过多，请稍后再试。':status===400||status===403||status===404||status===409?'无法创建账户。请核对账号和密码；如果填了邀请码，请确认邀请码有效。':'未收到注册确认。请先用刚设置的账号尝试登录，不要立即重复提交。');
      }
    }finally{clearTimeout(timeout);request.current=null;if(!controller.signal.aborted||controller.signal.reason==='timeout'){setSubmitting(false);busyChanged(false);}}
  };
  return <><p>{selfSignup?'创建独立的商户账户，不需要付款。已有账户请直接登录。':'使用邀请人提供的一次性邀请码创建独立的商户账户，不需要付款。'}</p><form onSubmit={submit} aria-label={selfSignup?'自助注册':'邀请注册'}>
    {inviteEnabled&&<label>邀请码{selfSignup?'（选填）':''}<input type="password" value={invite} onChange={event=>setInvite(event.target.value)} disabled={submitting} maxLength={128} autoComplete="off" required={!selfSignup}/></label>}
    <label>新账号<input value={username} onChange={event=>setUsername(event.target.value)} disabled={submitting} autoCapitalize="none" spellCheck={false} autoComplete="username" minLength={3} maxLength={32} pattern="[a-z0-9][a-z0-9_.\-]{2,31}" aria-describedby="invite-username-rule" required/></label><small id="invite-username-rule" className="muted">3–32 位小写英文字母、数字、点、下划线或连字符，首位为字母或数字。</small>
    <label>设置密码<input type="password" value={password} onChange={event=>setPassword(event.target.value)} disabled={submitting} autoComplete="new-password" maxLength={72} aria-describedby="invite-password-rule" required/></label><small id="invite-password-rule" className="muted">12–72 个 UTF-8 字节。请不要使用其他网站的密码。</small>
    <label>确认密码<input type="password" value={confirm} onChange={event=>setConfirm(event.target.value)} disabled={submitting} autoComplete="new-password" maxLength={72} required/></label>
    {problem&&<p className="error-text" role="alert">{problem}</p>}
    <button className="button primary full" type="submit" disabled={submitting}>{submitting?'正在创建…':'创建账户'} <ArrowRight size={16}/></button>
    <button className="button text-button full" type="button" onClick={back} disabled={submitting}><ArrowLeft size={15}/> 返回登录</button>
  </form><div className="modal-foot"><Shield size={14}/> 创建成功后请使用新账户登录。{inviteEnabled?'邀请码只可使用一次。':''}</div></>;
}
