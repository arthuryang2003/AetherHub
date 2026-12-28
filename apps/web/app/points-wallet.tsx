'use client';

import {Gift,RefreshCw,Shield,Wallet} from 'lucide-react';
import {useEffect,useRef,useState,type FormEvent} from 'react';
import {api,ApiError,body,displayPoints,emailCookieMode,esc,minorPoints,points,when,type PointsPrecision} from './api-client';
import './points-wallet.css';

const ACTIVITY = {credit:'发放 / 兑换',freeze:'冻结',charge:'扣减',release:'解冻'} as const;
type Activity = keyof typeof ACTIVITY;
type Filter = '' | Activity;
type MinorEntry = {run_id:string;type:Activity;at:string;amount_minor:number;unit:'point_minor'};
type WalletView = {
  balance_points:number;available_points:number;held_points:number;unit:'points';can_issue_codes?:boolean;can_manage_admins?:boolean;
  precision?:PointsPrecision;
  items:{run_id:string;type:Activity;at:string;amount_points:number;unit:'points'}[];
  items_minor?:MinorEntry[];
};
type Redemption = {code:string;key:string};
type IssueKind = 'invite' | 'points';
type OwnerKind = IssueKind | 'revoke';
type Issued = {code:string;expires_at:string;kind:IssueKind};
type Notice = {message:string;error?:boolean};
const LIMIT = 50;
const MAX_POINTS = 1000;

function walletView(value:WalletView) {
  if (value?.unit!=='points' || !Array.isArray(value.items) || ![value.balance_points,value.available_points,value.held_points].every(Number.isSafeInteger)) {
    throw new ApiError('平台返回了无效的点数钱包数据。',200);
  }
  return value;
}

function knownFailure(error:unknown) {
  return error instanceof ApiError && [400,401,403,404,405,409,429].includes(error.status) && Boolean(error.code);
}

function failureText(error:unknown) {
  if (error instanceof ApiError) {
    if (error.status===401) return '会话已失效，请重新登录。';
    if (error.status===403) return '当前账号未获授权执行此操作。';
    if (error.status===429) return '操作过于频繁，请稍后再试。';
  }
  return '平台未能处理此请求。';
}

type AdminChange = {email:string;action:'grant'|'remove'};

function EmailAdmins({disabled}:{disabled:boolean}) {
  const [email,setEmail]=useState('');
  const [admins,setAdmins]=useState<string[]|null>(null);
  const [pending,setPending]=useState<AdminChange|null>(null);
  const [message,setMessage]=useState('');
  const [busy,setBusy]=useState(false);
  const [reload,setReload]=useState(0);
  const [failed,setFailed]=useState(false);
  const write=useRef<AbortController|null>(null);
  useEffect(()=>()=>{write.current?.abort();},[]);
  useEffect(()=>{
    const request=new AbortController();
    setFailed(false);
    void api<{admins:string[]}>('/owner/email-admins',{signal:request.signal}).then(value=>{
      if (!Array.isArray(value.admins)) throw new Error('Invalid response');
      if (!request.signal.aborted) setAdmins(value.admins);
    }).catch(()=>{if (!request.signal.aborted) setFailed(true);});
    return ()=>request.abort();
  },[reload]);
  const blocked=disabled || busy || !admins;
  async function change() {
    if (!pending || blocked || write.current) return;
    const request=new AbortController();
    write.current=request;
    setBusy(true);
    try {
      const result=await api<{admin:boolean}>('/owner/email-admins',{...body(pending),signal:AbortSignal.any([request.signal,AbortSignal.timeout(15000)])});
      if (result.admin!==(pending.action==='grant')) throw new Error('Unexpected result');
      if (request.signal.aborted) return;
      setEmail('');
      setMessage(pending.action==='grant'?'已添加管理员。对方刷新积分与账单页面即可查看。':'已移除管理权限，账号仍可登录。');
    } catch (error) {
      if (request.signal.aborted) return;
      setMessage(error instanceof ApiError && error.code==='admin_target_unavailable'
        ?'请填写已完成注册的普通用户邮箱。主管理员不能在这里变更。'
        :knownFailure(error)?failureText(error):'未能确认操作结果，请核对下方管理员名单。');
    } finally {
      if (!request.signal.aborted) {
        write.current=null;
        setBusy(false);
        setPending(null);
        setAdmins(null);
        setReload(n=>n+1);
      }
    }
  }
  return <section className="points-wallet-owner-card" aria-labelledby="email-admin-title">
    <h3 id="email-admin-title">管理员管理</h3>
    <p className="muted">只有主管理员可以调整名单。请先让对方用邮箱完成注册。</p>
    <form className="points-wallet-form" onSubmit={e=>{
      e.preventDefault();
      if (!blocked && !pending) {
        setMessage('');
        setPending({email:email.trim().toLowerCase(),action:'grant'});
      }
    }}>
      <label>管理员邮箱<input type="email" autoComplete="off" autoCapitalize="none" spellCheck={false}
        value={email} onChange={e=>setEmail(e.target.value)} placeholder="name@example.com" required maxLength={254} disabled={blocked || !!pending}/></label>
      <button className="button outline" disabled={blocked || !!pending || !email.trim()}>添加管理员</button>
    </form>
    {pending&&<div className="points-wallet-confirm" role="group" aria-label="确认管理权限">
      <strong>{pending.email}</strong>
      <p>{pending.action==='grant'?'此账号将能签发邀请码和点数码，也能撤销普通受邀账号。':'移除后该账号仍可登录，已签发但未使用的邀请码将失效。'}</p>
      <div className="points-wallet-actions">
        <button className="button outline" type="button" disabled={blocked} onClick={()=>void change()}>{busy?'正在保存…':pending.action==='grant'?'确认添加':'确认移除'}</button>
        <button className="button outline" type="button" disabled={busy} onClick={()=>setPending(null)}>取消</button>
      </div>
    </div>}
    {message&&<p role="status">{message}</p>}
    <strong>其他管理员</strong>
    {failed?<button type="button" className="button outline" onClick={()=>setReload(n=>n+1)}>名单读取失败，重新加载</button>
      :admins===null?<p className="muted">正在读取名单…</p>:admins.length===0?<p className="muted">尚未添加其他管理员。</p>
      :admins.map(address=><div className="points-wallet-actions email-admin-row" key={address}>
        <span>{address}</span><button className="button outline points-wallet-danger" type="button" disabled={blocked || !!pending}
          onClick={()=>{setMessage('');setPending({email:address,action:'remove'});}}>移除权限</button>
      </div>)}
  </section>;
}

export function PointsWallet({touch,onUnavailable,registrationAvailable=false}:{touch:()=>void;onUnavailable:()=>void;registrationAvailable?:boolean}) {
  const [filter,setFilter]=useState<Filter>('');
  const [revision,refresh]=useState(0);
  const [loaded,setLoaded]=useState<{wallet:WalletView;filter:Filter}|null>(null);
  const [loading,setLoading]=useState(true);
  const [loadError,setLoadError]=useState('');
  const [code,setCode]=useState('');
  const [pending,setPending]=useState<Redemption|null>(null);
  const conflictingCode=useRef('');
  const [redeeming,setRedeeming]=useState(false);
  const [redeemNotice,setRedeemNotice]=useState<Notice|null>(null);
  const [grant,setGrant]=useState('');
  const [issued,setIssued]=useState<Issued|null>(null);
  const [target,setTarget]=useState('');
  const [confirmTarget,setConfirmTarget]=useState('');
  const [ownerBusy,setOwnerBusy]=useState<OwnerKind|null>(null);
  const [ownerUnknown,setOwnerUnknown]=useState<Partial<Record<OwnerKind,boolean>>>({});
  const [ownerNotice,setOwnerNotice]=useState<Notice|null>(null);
  const initial=useRef(true);
  const read=useRef<AbortController|null>(null);
  const write=useRef<AbortController|null>(null);
  const unavailable=useRef(onUnavailable);
  useEffect(()=>{unavailable.current=onUnavailable;},[onUnavailable]);
  useEffect(()=>()=>{write.current?.abort();},[]);
  useEffect(()=>{
    const request=new AbortController();
    read.current=request;
    setLoading(true);
    setLoadError('');
    void api<WalletView>(filter?`/wallet?type=${filter}&limit=${LIMIT}`:'/wallet',{signal:request.signal}).then(raw=>{
      if (request.signal.aborted) return;
      const wallet=walletView(raw);
      initial.current=false;
      setLoaded({wallet,filter});
      if (!wallet.can_issue_codes) setIssued(null);
    }).catch((error:unknown)=>{
      if (request.signal.aborted) return;
      const first=initial.current;
      initial.current=false;
      if (first && error instanceof ApiError && [404,405].includes(error.status)) unavailable.current();
      else {
        if (error instanceof ApiError && [401,403].includes(error.status)) {
          setLoaded(null);
          setIssued(null);
        }
        setLoadError(`未能读取点数钱包：${failureText(error)}`);
      }
    }).finally(()=>{
      if (!request.signal.aborted) setLoading(false);
    });
    return ()=>{request.abort();};
  },[filter,revision]);

  async function redeem(attempt:Redemption) {
    if (!loaded || write.current || loading || loadError) return;
    const request=new AbortController();
    write.current=request;
    setPending(attempt);
    setRedeeming(true);
    setRedeemNotice(null);
    try {
      const wallet=walletView(await api<WalletView>('/wallet/redeem',{
        ...body({code:attempt.code}),signal:request.signal,headers:{'Idempotency-Key':attempt.key},
      }));
      if (request.signal.aborted) return;
      read.current?.abort();
      // A redemption returns the unfiltered wallet. Reload to restore the selected activity view.
      setLoaded({wallet,filter:''});
      setPending(null);
      setCode('');
      setRedeemNotice({message:'兑换成功，点数已计入钱包。'});
      refresh(value=>value+1);
      touch();
    } catch (error) {
      if (request.signal.aborted) return;
      if (error instanceof ApiError && error.code==='invalid_wallet_code' && error.status===400) {
        setPending(null);
        setCode('');
        setRedeemNotice({message:'此兑换码不可用。请确认它是点数兑换码，且尚未使用或过期。',error:true});
      } else if (error instanceof ApiError && error.code==='idempotency_conflict' && error.status===409) {
        conflictingCode.current=attempt.code;
        setPending(null);
        setCode('');
        setRedeemNotice({message:'无法核对这次兑换。请刷新流水并联系管理员，不要重新提交此兑换码。',error:true});
      } else if (error instanceof ApiError && error.code==='wallet_balance_limit' && error.status===409) {
        setPending(null);
        setRedeemNotice({message:'钱包已达到点数上限。本次未兑换，兑换码未使用。',error:true});
      } else {
        setRedeemNotice({message:'尚未确认兑换结果。可以刷新流水，或手动使用原请求核对；系统不会自动重试或生成新的兑换请求。',error:true});
      }
    } finally {
      if (write.current===request) write.current=null;
      if (!request.signal.aborted) setRedeeming(false);
    }
  }

  function submitRedemption(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || write.current || !loaded || loading || loadError) return;
    const entered=code.trim();
    if (!/^pts_[a-f0-9]{48}$/.test(entered)) {
      setRedeemNotice({message:'请输入有效格式的点数兑换码（以 pts_ 开头）。邀请码不能兑换。',error:true});
      return;
    }
    if (entered===conflictingCode.current) {
      setRedeemNotice({message:'此兑换请求尚未核对，请检查流水并联系管理员，不要重新提交。',error:true});
      return;
    }
    if (typeof globalThis.crypto?.randomUUID!=='function') {
      setRedeemNotice({message:'当前页面无法生成安全的请求编号。请在受信任的 HTTPS 页面使用点数兑换。',error:true});
      return;
    }
    void redeem({code:entered,key:globalThis.crypto.randomUUID()});
  }

  async function ownerAction(kind:OwnerKind) {
    if (!loaded?.wallet.can_issue_codes || loading || loadError || write.current || ownerUnknown[kind] || issued || (kind==='invite' && !registrationAvailable) || (confirmTarget && kind!=='revoke')) return;
    const amount=Number(grant);
    if (kind==='points' && (!/^\d+$/.test(grant) || !Number.isSafeInteger(amount) || amount<1 || amount>MAX_POINTS)) {
      setOwnerNotice({message:'请输入 1–1,000 之间的整数点数。',error:true});
      return;
    }
    if (kind==='revoke' && (!confirmTarget || confirmTarget!==target.trim())) return;
    const request=new AbortController();
    write.current=request;
    setOwnerBusy(kind);
    setOwnerNotice(null);
    try {
      if (kind==='revoke') {
        await api<void>(`/owner/accounts/${esc(confirmTarget)}/revoke`,{...body({}),signal:request.signal});
        if (request.signal.aborted) return;
        setTarget('');
        setConfirmTarget('');
        setOwnerNotice({message:'已撤销此账号的访问权限，并使其现有会话失效。'});
      } else {
        const result=await api<Omit<Issued,'kind'>>(kind==='invite'?'/owner/invites':'/owner/point-codes',{
          ...body(kind==='points'?{points:amount}:{}),signal:request.signal,
        });
        if (request.signal.aborted) return;
        const pattern=kind==='invite'?/^inv_[a-f0-9]{48}$/:/^pts_[a-f0-9]{48}$/;
        if (!pattern.test(result?.code) || !Number.isFinite(Date.parse(result.expires_at))) throw new ApiError('无效的代码响应。',201);
        setIssued({...result,kind});
        if (kind==='points') setGrant('');
      }
    } catch (error) {
      if (request.signal.aborted) return;
      if (kind==='invite' && error instanceof ApiError && error.status===503 && error.code==='registration_unavailable') {
        setOwnerNotice({message:'邀请码注册未开放，无法签发邀请码。',error:true});
      } else if (knownFailure(error)) {
        setOwnerNotice({message:kind==='revoke' && error instanceof ApiError && error.status===404?'未找到可撤销的受邀注册账号。':failureText(error),error:true});
      } else {
        setOwnerUnknown(previous=>({...previous,[kind]:true}));
        setConfirmTarget('');
        setOwnerNotice({message:kind==='revoke'?'撤销结果未确认。请先核对账号状态，不要重复撤销。':'签发结果未确认。系统不会重复签发，也无法再次读取可能已签发的代码。',error:true});
      }
    } finally {
      if (write.current===request) write.current=null;
      if (!request.signal.aborted) setOwnerBusy(null);
    }
  }

  const wallet=loaded?.wallet;
  const busy=redeeming || ownerBusy!==null;
  const locked=busy || loading || !!loadError;
  const minorEntries=loaded?.filter===filter&&Array.isArray(wallet?.items_minor)?wallet.items_minor:undefined;
  const entries=loaded?.filter===filter?wallet?.items:undefined;
  const hasEntries=minorEntries?minorEntries.length>0:!!entries?.length;
  return <section className="section-page page-enter points-wallet">
    <div className="eyebrow"><Wallet size={15}/> POINTS WALLET</div>
    <h1>积分与账单<span>.</span></h1>
    <p className="muted">积分仅供站内平台模型等能力使用，不对应现金，不支持充值、提现或退款。个人 API Key 与普通 CPU 应用不消耗平台积分。</p>
    <dl className="points-wallet-balances" aria-label="积分概览">
      <div className="panel"><dt>可用积分</dt><dd>{displayPoints(wallet?.available_points,wallet?.precision?.available_minor)}</dd></div>
      <div className="panel"><dt>冻结积分</dt><dd>{displayPoints(wallet?.held_points,wallet?.precision?.held_minor)}</dd></div>
      <div className="panel"><dt>积分余额</dt><dd>{displayPoints(wallet?.balance_points,wallet?.precision?.balance_minor)}</dd></div>
    </dl>
    {loadError&&<p className="error-text" role="status">{loadError}</p>}
    <section className="panel points-wallet-panel" aria-labelledby="wallet-redeem-heading">
      <h2 id="wallet-redeem-heading"><Gift size={18}/> 兑换点数</h2>
      <p className="muted">每个点数兑换码仅可使用一次；邀请码只用于注册。</p>
      <form onSubmit={submitRedemption} className="points-wallet-form">
        <label>点数兑换码<input value={code} onChange={e=>setCode(e.target.value)} placeholder="pts_…" autoComplete="off" spellCheck={false} autoCapitalize="none" maxLength={72} disabled={!wallet || locked || !!pending} required/></label>
        <button className="button primary" disabled={!wallet || locked || !!pending || !code.trim()}>{redeeming?'正在核对…':'兑换点数'}</button>
      </form>
      {redeemNotice&&<p role="status" className={redeemNotice.error?'error-text':'green-text'}>{redeemNotice.message}</p>}
      {pending&&!redeeming&&<div className="points-wallet-actions"><button className="button outline" type="button" onClick={()=>void redeem(pending)} disabled={!wallet || locked}>使用原请求核对</button></div>}
    </section>
    <section className="panel points-wallet-panel" aria-labelledby="wallet-activity-heading" aria-busy={loading}>
      <div className="points-wallet-head"><h2 id="wallet-activity-heading">点数流水</h2><div className="points-wallet-actions">
        <label>类型<select value={filter} onChange={e=>setFilter(e.target.value as Filter)} disabled={!wallet || busy}><option value="">全部</option>{Object.entries(ACTIVITY).map(([type,label])=><option key={type} value={type}>{label}</option>)}</select></label>
        <button className="button outline" type="button" onClick={()=>refresh(value=>value+1)} disabled={busy || loading}><RefreshCw size={15}/> 刷新流水</button>
      </div></div>
      {loading?<p className="muted" role="status">正在读取积分流水…</p>:loadError?null:hasEntries?<>
        <p className="muted">最多显示最近 {LIMIT} 条符合条件的记录。</p>
        <table className="points-wallet-table"><thead><tr><th scope="col">类型</th><th scope="col">积分</th><th scope="col">时间</th></tr></thead><tbody>
          {minorEntries?minorEntries.map((item,index)=><tr key={`${item.run_id}:${item.type}:${item.at}:${index}`}><td>{ACTIVITY[item.type]||'未知'}</td><td>{minorPoints(item.amount_minor)}</td><td><time dateTime={item.at}>{when(item.at)}</time></td></tr>):
            entries?.map((item,index)=><tr key={`${item.run_id}:${item.type}:${item.at}:${index}`}><td>{ACTIVITY[item.type]||'未知'}</td><td>{points(item.amount_points)}</td><td><time dateTime={item.at}>{when(item.at)}</time></td></tr>)}
        </tbody></table>
      </>:<p className="muted">暂无符合条件的积分记录。</p>}
    </section>
    {wallet?.can_issue_codes&&<section className="panel points-wallet-panel" aria-labelledby="wallet-owner-heading">
      <h2 id="wallet-owner-heading"><Shield size={18}/> 管理员操作</h2>
      {emailCookieMode && wallet.can_manage_admins && <EmailAdmins disabled={locked || !!issued || !!confirmTarget}/>}
      <p className="muted">邀请码和点数兑换码均为一次性，有效期 24 小时。每个代码只在签发成功后显示一次，请仅发送给预定的接收者。</p>
      <div className="points-wallet-owner-grid">
        {registrationAvailable&&<div className="points-wallet-owner-card"><h3>邀请码</h3><p className="muted">{emailCookieMode?'仅供一位新用户完成邮箱内测注册。签发后可查看有效期。':'供新用户注册时使用，不可兑换点数。'}</p><button className="button outline" type="button" onClick={()=>void ownerAction('invite')} disabled={locked || !!issued || !!confirmTarget || !!ownerUnknown.invite}>{ownerBusy==='invite'?'正在签发…':'签发邀请码'}</button></div>}
        <form className="points-wallet-owner-card" onSubmit={e=>{e.preventDefault();void ownerAction('points');}}><h3>点数兑换码</h3><label>点数（1–1,000）<input type="number" min={1} max={MAX_POINTS} step={1} value={grant} onChange={e=>setGrant(e.target.value)} required disabled={locked || !!issued || !!confirmTarget || !!ownerUnknown.points}/></label><button className="button outline" disabled={locked || !!issued || !!confirmTarget || !!ownerUnknown.points || !grant}>{ownerBusy==='points'?'正在签发…':'签发点数码'}</button></form>
      </div>
      {issued&&<div className="points-wallet-issued" aria-label="新签发的代码">
        <strong>{issued.kind==='invite'?'新邀请码':'新点数兑换码'}（仅显示本次）</strong>
        <code>{issued.code}</code><p className="muted">有效期至 {when(issued.expires_at)}，关闭后无法再次查看。</p>
        <button className="button outline" type="button" onClick={()=>setIssued(null)}>关闭并隐藏代码</button>
      </div>}
      <div className="points-wallet-owner-card">
        <h3>撤销受邀账号</h3><p className="muted">仅适用于通过邀请码注册的用户。撤销后现有会话失效，且该账号不能再登录。</p>
        <form className="points-wallet-form" onSubmit={e=>{e.preventDefault();if (!write.current&&!locked&&!issued&&!ownerUnknown.revoke) {setOwnerNotice(null);setConfirmTarget(target.trim());}}}>
          <label>用户名<input value={target} onChange={e=>setTarget(e.target.value)} autoComplete="off" spellCheck={false} autoCapitalize="none" minLength={3} maxLength={emailCookieMode?55:32} pattern={emailCookieMode?'member_[a-f0-9]{48}':'[a-z0-9][a-z0-9_.\\-]{2,31}'} disabled={locked || !!confirmTarget || !!issued || !!ownerUnknown.revoke} required/></label>
          <button className="button outline" disabled={locked || !!issued || !!confirmTarget || !!ownerUnknown.revoke || !target}>检查撤销对象</button>
        </form>
        {confirmTarget&&<div className="points-wallet-confirm" role="group" aria-label="确认撤销账号"><p>确定撤销 <strong>{confirmTarget}</strong> 的访问权限？此操作无法在此处撤回。</p><div className="points-wallet-actions"><button className="button outline points-wallet-danger" type="button" onClick={()=>void ownerAction('revoke')} disabled={locked}>{ownerBusy==='revoke'?'正在撤销…':'确认撤销'}</button><button className="button outline" type="button" onClick={()=>setConfirmTarget('')} disabled={ownerBusy==='revoke'}>取消</button></div></div>}
      </div>
      {ownerNotice&&<p role="status" className={ownerNotice.error?'error-text':'green-text'}>{ownerNotice.message}</p>}
    </section>}
  </section>;
}
