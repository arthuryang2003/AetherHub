export type EmailChallenge={id:string;email:string;resendAt:number;expiresAt:number;delivery:'accepted'|'unknown'};
/** resend: this code is finished. wait: rate limited. confirm: outcome unknown, ask for the session. */
export type AuthProblem={text:string;next:'stay'|'resend'|'wait'|'confirm'|'invite';waitUntil?:number};

export function emailInput(value:string){
  const email=value.trim().toLowerCase();
  const [local,domain,extra]=email.split('@');
  const atom="[a-z0-9!#$%&'*+/=?^_{|}~-]+";
  const mailbox=new RegExp(`^${atom}(?:\\.${atom})*$`);
  const host=/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/;
  return email.length<=254&&extra===undefined&&local.length<=64&&mailbox.test(local)&&!!domain&&host.test(domain)?email:null;
}
/** Accepts typing, a pasted code with separators or full-width digits, or a pasted sentence. */
export function codeInput(value:string){
  const text=value.normalize('NFKC');
  return (/(?<!\d)\d{6}(?!\d)/.exec(text)?.[0]||text.replace(/\D/g,'')).slice(0,6);
}
export function readChallenge(value:unknown,email:string,now=Date.now()):EmailChallenge|null{
  const v=value as Record<string,unknown>|null;
  const seconds=(n:unknown,min:number)=>typeof n==='number'&&Number.isSafeInteger(n)&&n>=min&&n<=3600;
  if(!v||typeof v!=='object'||typeof v.challenge_id!=='string'||!/^ech_[-_A-Za-z0-9]{1,128}$/.test(v.challenge_id)||!seconds(v.expires_in,1)||!seconds(v.resend_after,0)||v.delivery!=='accepted'&&v.delivery!=='unknown')return null;
  return {id:v.challenge_id,email,expiresAt:now+(v.expires_in as number)*1000,resendAt:now+(v.resend_after as number)*1000,delivery:v.delivery};
}
export const secondsLeft=(until:number,now=Date.now())=>Math.max(0,Math.ceil((until-now)/1000));
export const clock=(seconds:number)=>`${Math.floor(seconds/60)}:${String(seconds%60).padStart(2,'0')}`;
export function retryAfter(header:string|null,now=Date.now()){
  if(!header)return undefined;
  const seconds=/^\d{1,6}$/.test(header.trim())?Number(header):Math.ceil((Date.parse(header)-now)/1000);
  return Number.isFinite(seconds)&&seconds>=0?Math.min(seconds,86400):undefined;
}

export function authProblem(error:unknown,step:'start'|'verify',now=Date.now()):AuthProblem{
  const {status=0,code,retryAfter:wait}=(error&&typeof error==='object'?error:{}) as {status?:number;code?:string;retryAfter?:number};
  if(code==='email_rate_limited'||status===429)return {text:step==='start'?'验证码请求太频繁，请等倒计时结束后再试。':'尝试次数太多，请等倒计时结束后再试。',next:'wait',waitUntil:now+(wait??60)*1000};
  if(code==='invalid_email')return {text:'这个邮箱地址不能使用，请检查后重试。',next:'stay'};
  if(code==='invalid_code')return {text:'验证码不正确，请核对最新一封邮件。',next:'stay'};
  if(code==='invite_required')return {text:'首次注册需要邀请码，请填写后继续。',next:'invite'};
  if(code==='invalid_invite')return {text:'邀请码无效、已过期或已使用。请核对或联系管理员获取新码。',next:'invite'};
  if(code==='code_expired')return {text:'验证码已失效，请重新获取。',next:'resend'};
  if(code==='challenge_used')return {text:'这个验证码已经用过，请重新获取。',next:'confirm'};
  if(code==='email_unavailable'||status===503)return {text:step==='start'?'邮件服务暂时不可用，验证码没有发出。请稍后重试。':'登录服务暂时不可用，请稍后重试。',next:step==='start'?'stay':'confirm'};
  if(status===403)return {text:'当前页面或账户不能登录。请从正式网址重新打开，仍不行请联系管理员。',next:'stay'};
  if(status===0||status>=500||status>=200&&status<300)return step==='start'?{text:'没有收到发信回执。请检查邮箱，倒计时结束后可重新获取。',next:'wait',waitUntil:now+60_000}:{text:'没有收到登录结果，请检查网络后重试。',next:'confirm'};
  return {text:step==='start'?'没有发送验证码，请稍后重试。':'没有完成登录，请重新获取验证码。',next:step==='start'?'stay':'resend'};
}
