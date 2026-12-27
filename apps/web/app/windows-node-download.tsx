'use client';

import {Box, Download, X} from 'lucide-react';
import {useEffect, useRef, useState} from 'react';
import {api, apiResponse, ApiError, body, errorText, sessionActor} from './api-client';
import {readWindowsPackage, sha256, verifiedWindowsRelease, windowsDownloadPath as path, windowsReleaseKey,
  windowsUnsignedProfile, type WindowsRelease} from './windows-download-policy';

export const windowsSize = (bytes: number) => bytes < 1024 ? `${bytes} B` :
  bytes < 1024 * 1024 ? `${(bytes / 1024).toFixed(1)} KiB` : `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;

const unsignedWarning = '此安装包没有 Authenticode 发布者签名。Windows SmartScreen 或组织策略阻止时请停止，勿关闭系统保护。';
type DownloadStage = 'terms' | 'authorize' | 'download' | 'verify';
type Notice = {text: string; error?: boolean};

function downloadProblem(error: unknown) {
  if (error instanceof ApiError && error.status === 404) return '当前账号或版本已无法下载，请重新检查内测资格。';
  if (error instanceof ApiError && error.code === 'windows_release_changed') return '安装包版本已变更，请重新检查版本并阅读协议。';
  if (error instanceof DOMException && error.name === 'TimeoutError') return '等待服务器响应超时，请重试。';
  return errorText(error);
}

export function WindowsDownloadCard({release, signedIn, signIn, retry}: {
  release?: WindowsRelease; signedIn: boolean; signIn: () => void; retry?: () => void;
}) {
  const internal = release?.channel === 'internal-test';
  const isTester = release?.profile === windowsUnsignedProfile;
  const [terms, setTerms] = useState('');
  const [accepted, setAccepted] = useState(false);
  const [riskAccepted, setRiskAccepted] = useState(false);
  const [stage, setStage] = useState<DownloadStage | null>(null);
  const [percent, setPercent] = useState(0);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [reviewError, setReviewError] = useState('');
  const current = useRef<AbortController | null>(null);
  const reviewedActor = useRef<string | undefined>(undefined);
  const dialog = useRef<HTMLDialogElement>(null);
  const reviewButton = useRef<HTMLButtonElement>(null);
  const status = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const unsubscribe = sessionActor.watch(() => {
      current.current?.abort();
      current.current = null;
      reviewedActor.current = undefined;
      dialog.current?.close();
      setStage(null);
      setTerms('');
      setReviewError('');
      setNotice(null);
      setAccepted(false);
      setRiskAccepted(false);
      setPercent(0);
    });
    return () => { unsubscribe(); current.current?.abort(); current.current = null; };
  }, []);

  function closeReview() {
    current.current?.abort();
    current.current = null;
    reviewedActor.current = undefined;
    dialog.current?.close();
    setStage(null);
    setTerms('');
    setReviewError('');
    setAccepted(false);
    setRiskAccepted(false);
  }

  async function act(action: 'review' | 'save') {
    if (!release || !signedIn || current.current || !window.isSecureContext) return;
    if (action === 'save' && (!terms || !accepted || isTester && !riskAccepted)) return;
    const actor = sessionActor.take();
    if (!actor) { setNotice({text: '请先登录后再审核安装协议。', error: true}); return; }
    if (action === 'save' && reviewedActor.current !== actor) {
      closeReview();
      setNotice({text: '登录状态已变更，请重新审核协议。', error: true});
      return;
    }
    const ctrl = new AbortController();
    current.current = ctrl;
    const signal = AbortSignal.any([ctrl.signal, AbortSignal.timeout(action === 'review' ? 15000 : 90000)]);
    const sameActor = () => !ctrl.signal.aborted && sessionActor.take() === actor;
    setNotice(null);
    setReviewError('');
    setPercent(0);
    try {
      if (action === 'review') {
        setStage('terms');
        setTerms('');
        setAccepted(false);
        setRiskAccepted(false);
        if (internal && !dialog.current?.open) dialog.current?.showModal();
        const data = await api<{release: unknown; terms: unknown}>(`${path}/terms`, {signal});
        const actual = verifiedWindowsRelease(data.release);
        if (!actual || windowsReleaseKey(actual) !== windowsReleaseKey(release) || typeof data.terms !== 'string') {
          throw new Error('安装包版本已变更，请重新检查版本并阅读协议。');
        }
        const text = new TextEncoder().encode(data.terms);
        if (!text.length || text.length > 32768 || await sha256(text) !== actual.terms_sha256) throw new Error('协议校验失败，未授权下载。');
        if (sameActor()) { reviewedActor.current = actor; setTerms(data.terms); }
        return;
      }

      setStage('authorize');
      if (internal) {
        dialog.current?.close();
        status.current?.focus();
        setTerms('');
      }
      const consent = await apiResponse(`${path}/consent`, {...body({accepted: true, version: release.version, sha256: release.sha256,
        terms_version: release.terms_version, terms_sha256: release.terms_sha256, manifest_sha256: release.manifest_sha256,
        ...(isTester ? {unsigned_risk_accepted: true} : {})}), signal});
      if (consent.status !== 204) throw new ApiError('未能确认该版本的下载授权，请重新检查版本和资格。', consent.status,
        consent.status === 409 ? 'windows_release_changed' : undefined);
      if (!sameActor()) return;
      const response = await apiResponse(path, {signal});
      if (response.status === 404) throw new ApiError('', 404);
      if (response.status !== 200 || response.headers.get('content-type') !== 'application/octet-stream' || !response.body) {
        throw new Error('服务器未提供本次授权的安装包。');
      }
      setStage('download');
      const bytes = await readWindowsPackage(response.body, release.size_bytes, setPercent);
      setStage('verify');
      if (await sha256(bytes) !== release.sha256) throw new Error('安装包校验失败，文件没有保存。');
      signal.throwIfAborted();
      if (!sameActor()) return;
      const link = document.createElement('a');
      const url = URL.createObjectURL(new Blob([bytes], {type: 'application/octet-stream'}));
      link.href = url;
      link.download = isTester ? 'aether-node-windows-amd64-cuda-unsigned-test.exe' : 'aether-node-windows-amd64.exe';
      document.body.appendChild(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 30000);
      setNotice({text: '安装包已校验，请在浏览器下载记录中打开安装程序。安装后启动 AetherHub，输入设备配对码继续。'});
    } catch (error) {
      if (!sameActor()) return;
      if (internal && action === 'review') setReviewError(downloadProblem(error));
      else setNotice({text: downloadProblem(error), error: true});
    } finally {
      if (current.current === ctrl) {
        current.current = null;
        setStage(null);
        if (action === 'save') { setAccepted(false); setRiskAccepted(false); }
      }
    }
  }

  const busy = stage !== null;
  const primary = internal ? 'av-button av-primary' : 'button primary';
  const secondary = internal ? 'av-button' : 'button outline';
  const profileName = release?.profile === 'base' ? '基础版' : isTester ? 'CUDA 版 · 未签名' : 'CUDA 版';
  const termsContent = release && terms && <>
    <p>协议版本 {release.terms_version}</p>
    <pre tabIndex={0} aria-label="安装协议全文" className="windows-terms-text">{terms}</pre>
    <label className="windows-accept"><input type="checkbox" checked={accepted} disabled={busy} onChange={event => setAccepted(event.target.checked)}/>
      <span>我已阅读并同意此版本协议，并确认我有权在目标地区和设备上安装。</span></label>
    {isTester && <label className="windows-accept"><input type="checkbox" checked={riskAccepted} disabled={busy} onChange={event => setRiskAccepted(event.target.checked)}/>
      <span>我另行确认未签名风险，并会遵守 SmartScreen 和设备管理策略。被阻止时停止安装。</span></label>}
    <button type="button" className={primary} disabled={!accepted || isTester && !riskAccepted || busy} onClick={() => void act('save')}>
      <Download size={16}/> 同意并下载
    </button>
  </>;

  if (internal && release) return <div className="av-download-release">
    <button ref={reviewButton} type="button" className={primary} aria-haspopup="dialog" disabled={busy} onClick={() => void act('review')}>
      <Download size={18}/> {notice?.error ? '重新审核并下载' : '下载 Windows 客户端'}
    </button>
    <p className="av-download-facts">Windows x64 · {profileName} · 内测 · v{release.version} · {windowsSize(release.size_bytes)}</p>
    <p className={isTester ? 'av-download-risk' : 'av-download-facts'}>{isTester ? unsignedWarning : '已签名内测包。安装前请在 Windows 中核对发布者。'}</p>
    <div ref={status} className="av-download-status" tabIndex={-1}>
      <p role="status">{stage === 'authorize' ? '正在确认下载授权…' : stage === 'verify' ? '正在校验安装包 SHA-256…' :
        stage === 'download' ? `正在接收安装包 · ${percent}%` : notice && !notice.error ? notice.text : ''}</p>
      {stage === 'download' && <progress aria-label="安装包下载进度" value={percent} max={100}/>}
      {notice?.error && <p role="alert" className="av-error">{notice.text}</p>}
    </div>
    {notice?.error && retry && <button type="button" className={secondary} onClick={retry}>重新检查版本和资格</button>}
    <details className="av-download-technical"><summary>安装包技术详情</summary>
      <p>{release.size_bytes.toLocaleString('zh-CN')} 字节 · 安装包上限 16 MiB · 协议 {release.terms_version}</p>
      <p>SHA-256 <code>{release.sha256}</code></p>
      {isTester && <p>SHA-256 用来核对文件完整性，发布者身份须通过代码签名确认。</p>}
    </details>
    <dialog ref={dialog} className="av-dialog av-windows-terms" aria-labelledby="av-windows-terms-title"
      onCancel={event => {event.preventDefault(); closeReview();}}
      onKeyDown={event => {
        if (event.key !== 'Tab') return;
        const controls = [...event.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), pre[tabindex]')];
        const first = controls[0], last = controls.at(-1);
        if (document.activeElement === (event.shiftKey ? first : last)) {
          event.preventDefault();
          (event.shiftKey ? last : first)?.focus();
        }
      }}
      onClose={() => {if (!current.current) reviewButton.current?.focus();}}>
      <div className="av-dialog-head"><h2 id="av-windows-terms-title">Windows 安装协议</h2>
        <button className="av-icon" type="button" aria-label="关闭安装协议" onClick={closeReview}><X size={20}/></button></div>
      {stage === 'terms' && <p role="status">正在读取和校验协议…</p>}
      {reviewError && <><p role="alert" className="av-error">{reviewError}</p>
        {retry && <button type="button" className={secondary} onClick={() => {closeReview(); retry();}}>重新检查版本和资格</button>}</>}
      {isTester && <p className="av-download-risk">{unsignedWarning}</p>}
      {termsContent}
      {terms && <button type="button" className={secondary} onClick={closeReview}>暂不接受</button>}
    </dialog>
  </div>;

  return <article className="panel node-download">
    <div className="node-card-heading"><div className="app-icon"><Box size={19}/></div><div><h3>Windows x64</h3><p>图形安装程序 · 自有电脑算力</p></div></div>
    {!release ? <p className="muted">尚未发布通过审核的 Windows 安装程序。</p> : <>
      <p>v{release.version} · {windowsSize(release.size_bytes)} · {profileName}</p>
      {isTester && <p role="note">{unsignedWarning}</p>}
      <p>包 SHA-256：<code>{release.sha256}</code></p>
      {!signedIn ? <button type="button" className={primary} onClick={signIn}>登录后查看安装协议</button> : !terms ?
        <button type="button" className={secondary} disabled={busy} onClick={() => void act('review')}>查看此版本协议</button> : <>
          {termsContent}
          <button type="button" className={secondary} disabled={busy} onClick={closeReview}>暂不接受</button>
        </>}
      <p className="muted">安装前请核验发布者签名（未签名测试版除外）。打开安装器后仍需单独确认本机安装条款。</p>
    </>}
    {notice && <p role={notice.error ? 'alert' : 'status'}>{notice.text}</p>}
  </article>;
}
