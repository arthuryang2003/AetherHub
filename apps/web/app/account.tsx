'use client';

import {CreditCard,KeyRound,LogOut,Mail,Phone,Shield} from 'lucide-react';
import {Provider,Session} from './api-client';

const labels:Record<string,string>={wechat:'微信支付',wechat_pay:'微信支付',alipay:'支付宝',usdc:'USDC'};
const requirement:Record<string,string>={wechat:'人民币 · 需接入签名验证与真实支付回执',alipay:'人民币 · 需校验订单、商户和金额',usdc:'数字资产 · 需核准链及到账确认'};

export function PaymentChannels({providers,loading,error}:{providers:Provider[];loading:boolean;error:string}){
  return <section className="panel billing-channels"><div className="panel-head"><div><div className="eyebrow"><CreditCard size={14}/> DEPOSITS</div><h2>充值渠道</h2></div><span className="pill">非现金试用点数</span></div><p className="muted">当前主站不接受真实充值或退款；不会展示支付地址或二维码。任务解冻恢复可用点数，不是充值退款。</p>{error&&<p className="error-text" role="status">未能查询渠道状态：{error}</p>}<div className="billing-channel-grid">{['wechat','alipay','usdc'].map(id=>{const provider=providers.find(p=>p.id===id||(id==='wechat'&&p.id==='wechat_pay'));return <div key={id} className="billing-channel"><strong>{labels[id]}</strong><span className="pill">{loading?'查询中':provider?.available?'未开放操作':'未开通'}</span><p>{provider?.reason==='verified_integration_unavailable'?'尚未接入已验证的支付渠道':provider?.reason||requirement[id]}</p></div>;})}</div></section>;
}

export function Account({session,logout}:{session:Session;logout:()=>void}){
  return <section className="section-page page-enter"><div className="eyebrow"><Shield size={15}/> ACCOUNT & ACCESS</div><h1>账号与安全<span>.</span></h1><p>当前商户与可用登录方式。切换账户不会更改其他商户的实例、任务或账单。</p><div className="experience-info"><section className="panel"><div className="panel-head"><h2><KeyRound size={18}/> 当前账户</h2><span className="pill">{session.demo?'本地演示':'内部试用'}</span></div><dl><dt>账户名称</dt><dd>{session.display_name}</dd><dt>商户标识</dt><dd className="break-all">{session.tenant_id}</dd><dt>会话方式</dt><dd>{session.demo?'本地演示账号':'商户用户名和密码'}</dd></dl><button className="button outline" onClick={logout}><LogOut size={16}/> 退出并切换账户</button></section><section className="panel"><h2>账户验证</h2><dl><dt><Phone size={15}/> 实名手机验证</dt><dd>当前没有开放国内或国际手机实名核验。</dd><dt><Mail size={15}/> 邮箱和短信验证码</dt><dd>尚未接入邮箱绑定、短信验证码或自助重设密码。</dd></dl></section></div></section>;
}
