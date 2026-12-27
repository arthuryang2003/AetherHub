'use client';

import {ArrowRight, Orbit, X} from 'lucide-react';
import {useEffect, useRef, useState, type FormEvent} from 'react';
import {cookieSession, emailAuth, type Capabilities} from './api-client';
import {authProblem, clock, codeInput, emailInput, secondsLeft, type EmailChallenge} from './email-auth-policy';

export function EmailDialog({capabilities, capabilityError, retryCapabilities, close, complete}: {
  capabilities: Capabilities | null;
  capabilityError: boolean;
  retryCapabilities: () => void;
  close: () => void;
  complete: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const emailField = useRef<HTMLInputElement>(null);
  const codeField = useRef<HTMLInputElement>(null);
  const inviteField = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController | null>(null);
  const startedAt = useRef<string | undefined>(undefined);
  const [email, setEmail] = useState('');
  const [code, setCode] = useState('');
  const [invite, setInvite] = useState('');
  const [inviteOpen, setInviteOpen] = useState(false);
  const [inviteError, setInviteError] = useState(false);
  const [emailError, setEmailError] = useState(false);
  const [challenge, setChallenge] = useState<EmailChallenge | null>(null);
  const [busy, setBusy] = useState<'start' | 'verify' | null>(null);
  const [error, setError] = useState('');
  const [expired, setExpired] = useState(false);
  const [deadline, setDeadline] = useState(0);
  const [now, setNow] = useState(0);
  const ready = capabilities?.auth_mode === 'email-cookie';
  const remaining = secondsLeft(Math.max(deadline, challenge?.resendAt ?? 0), now);
  const validity = challenge ? secondsLeft(challenge.expiresAt, now) : 0;
  const verifyWait = secondsLeft(deadline, now);

  useEffect(() => {
    const element = dialog.current;
    const opener = document.activeElement;
    const viewport = window.visualViewport;
    const fit = () => {
      if (element && viewport) {
        element.style.setProperty('--av-visible-height', `${viewport.height}px`);
        element.style.setProperty('--av-visible-top', `${viewport.offsetTop}px`);
      }
    };
    element?.showModal();
    fit();
    viewport?.addEventListener('resize', fit);
    viewport?.addEventListener('scroll', fit);
    return () => {
      viewport?.removeEventListener('resize', fit);
      viewport?.removeEventListener('scroll', fit);
      request.current?.abort();
      element?.close();
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    };
  }, []);

  useEffect(() => {
    if (!ready || busy) return;
    if (inviteError) inviteField.current?.focus();
    else if (emailError && !challenge) emailField.current?.focus();
    else if (challenge && (startedAt.current !== challenge.id || !dialog.current?.contains(document.activeElement))) {
      startedAt.current = challenge.id;
      codeField.current?.focus();
    } else if (!challenge) emailField.current?.focus();
  }, [ready, challenge, busy, inviteError, emailError]);

  useEffect(() => {
    if (!challenge && deadline <= Date.now()) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [challenge, deadline]);

  async function send(event?: FormEvent) {
    event?.preventDefault();
    if (request.current || !ready || remaining) return;
    const address = emailInput(challenge?.email ?? email);
    if (!address) {
      setError('请输入有效的邮箱地址。');
      setEmailError(true);
      emailField.current?.focus();
      return;
    }
    const controller = new AbortController();
    request.current = controller;
    setBusy('start');
    setError('');
    setEmailError(false);
    setInviteError(false);
    try {
      const result = await emailAuth.start(address, AbortSignal.any([controller.signal, AbortSignal.timeout(20000)]));
      if (controller.signal.aborted) return;
      setNow(Date.now());
      setChallenge(result);
      setCode('');
      setExpired(false);
    } catch (cause) {
      if (controller.signal.aborted) return;
      const problem = authProblem(cause, 'start');
      setError(problem.text);
      setNow(Date.now());
      if (problem.waitUntil) setDeadline(problem.waitUntil);
    } finally {
      if (request.current === controller) {
        request.current = null;
        setBusy(null);
      }
    }
  }

  async function verify(event: FormEvent) {
    event.preventDefault();
    if (request.current || !challenge || code.length !== 6 || expired || !validity || deadline > Date.now()) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy('verify');
    setError('');
    setInviteError(false);
    try {
      const value = await emailAuth.verify({challenge_id: challenge.id, email: challenge.email, code, invite_code: inviteOpen ? invite.trim() : undefined},
        AbortSignal.any([controller.signal, AbortSignal.timeout(20000)]));
      if (!controller.signal.aborted) {
        cookieSession.accept(value);
        complete();
      }
    } catch (cause) {
      if (controller.signal.aborted) return;
      const problem = authProblem(cause, 'verify');
      if (problem.next === 'confirm') {
        const recovered = await cookieSession.check();
        if (controller.signal.aborted) return;
        if (recovered) {
          complete();
          return;
        }
      }
      setError(problem.text);
      if (problem.next === 'invite') {
        setInviteOpen(true);
        setInviteError(true);
      }
      if (problem.waitUntil) setDeadline(problem.waitUntil);
      if (problem.next === 'resend' || problem.next === 'confirm') setExpired(true);
    } finally {
      if (request.current === controller) {
        request.current = null;
        setBusy(null);
      }
    }
  }

  return <dialog ref={dialog} className="av-dialog" aria-labelledby="email-title"
    onKeyDown={event => {
      if (event.key !== 'Tab') return;
      const controls = [...event.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled)')]
        .filter(element => element.getClientRects().length > 0);
      const first = controls[0];
      const last = controls.at(-1);
      if (event.shiftKey ? document.activeElement === first : document.activeElement === last) {
        event.preventDefault();
        (event.shiftKey ? last : first)?.focus();
      }
    }}
    onCancel={event => {event.preventDefault(); if (busy !== 'verify') close();}}>
    <div className="av-dialog-head"><span className="av-brand"><Orbit size={21}/> AetherHub</span>
      <button type="button" className="av-icon" aria-label="关闭登录" onClick={close} disabled={busy === 'verify'}><X size={20}/></button>
    </div>
    <ol className="av-dialog-steps" aria-label="登录步骤">
      <li aria-current={!challenge ? 'step' : undefined}><span>1</span> 邮箱发码</li>
      <li aria-current={challenge ? 'step' : undefined}><span>2</span> 验证进入</li>
    </ol>
    <h2 id="email-title">{challenge ? '输入验证码' : '邮箱登录'}</h2>
    {!ready ? <div>
      {capabilityError || capabilities ? <><p role="alert">暂时无法确认邮箱登录服务。</p><button type="button" className="av-button" onClick={retryCapabilities}>重试</button></> : <p role="status">正在检查登录服务…</p>}
    </div> : challenge ? <form onSubmit={verify}>
      <p>{challenge.delivery === 'unknown' ? '发信状态待确认，请检查收件箱和垃圾邮件。' : <>请查看 <strong>{challenge.email}</strong> 的邮件。已有账号请留空邀请码直接登录；首次注册请展开填写邀请码。</>}</p>
      <label htmlFor="av-code">六位验证码</label>
      <input ref={codeField} id="av-code" value={code} onChange={event => {setCode(codeInput(event.target.value)); if (!inviteError && !expired && !verifyWait) setError('');}}
        onPaste={event => {
          event.preventDefault();
          setCode(codeInput(event.clipboardData.getData('text')));
          if (!inviteError && !expired && !verifyWait) setError('');
        }}
        inputMode="numeric" autoComplete="one-time-code" aria-invalid={error && !inviteError && !verifyWait ? true : undefined}
        aria-describedby="av-code-time av-auth-error" disabled={busy !== null}/>
      <p id="av-code-time" className="av-muted">{expired || !validity ? '验证码不可用，请重新获取。' : `有效期剩余 ${clock(validity)}`}</p>
      <button className="av-invite-toggle" type="button" aria-expanded={inviteOpen} aria-controls="av-invite-panel"
        disabled={busy !== null} onClick={() => {setInviteOpen(!inviteOpen); if (inviteError) {setInviteError(false); setError('');}}}>
        首次注册？填写邀请码
      </button>
      <div id="av-invite-panel" hidden={!inviteOpen}>
        <label htmlFor="av-invite">邀请码</label>
        <input ref={inviteField} id="av-invite" value={invite} maxLength={128} autoComplete="off" autoCapitalize="none" spellCheck={false}
          aria-invalid={inviteError || undefined} aria-describedby={inviteError ? 'av-auth-error' : undefined} disabled={busy !== null}
          onChange={event => {setInvite(event.target.value); if (inviteError) {setInviteError(false); setError('');}}}/>
      </div>
      <div id="av-auth-error" className="av-auth-error" aria-live="polite">{error}</div>
      <button className="av-button av-primary" disabled={busy !== null || code.length !== 6 || expired || !validity || deadline > now}>
        {busy === 'verify' ? '正在验证…' : verifyWait ? `稍后重试（${verifyWait} 秒）` : '登录'} <ArrowRight size={17}/>
      </button>
      <div className="av-dialog-links">
        <button type="button" disabled={busy !== null} onClick={() => {setChallenge(null); setCode(''); setError(''); setInvite(''); setInviteOpen(false); setInviteError(false);}}>修改邮箱</button>
        <button type="button" disabled={busy !== null || !!remaining} onClick={() => void send()}>{busy === 'start' ? '正在发送…' : remaining ? `重新发送（${remaining} 秒）` : '重新发送'}</button>
      </div>
    </form> : <form onSubmit={send}>
      {capabilities.public_registration_available === false
        ? <p>注册暂未开放，已有账号可直接收码登录。</p>
        : <p>内测期间，新用户注册需要邀请码。已有账号直接登录，无需邀请码。</p>}
      <label htmlFor="av-email">邮箱地址</label>
      <input ref={emailField} id="av-email" name="email" type="email" autoComplete="email" required maxLength={254}
        value={email} onChange={event => {setEmail(event.target.value); setEmailError(false); if (!remaining) setError('');}}
        aria-invalid={emailError || undefined}
        aria-describedby="av-auth-error" disabled={busy !== null} placeholder="name@example.com"/>
      <div id="av-auth-error" className="av-auth-error" aria-live="polite">{error}</div>
      <button className="av-button av-primary" disabled={busy !== null || !!remaining}>
        {busy ? '正在发送…' : remaining ? `获取验证码（${remaining} 秒）` : '获取验证码'} <ArrowRight size={17}/>
      </button>
    </form>}
  </dialog>;
}
