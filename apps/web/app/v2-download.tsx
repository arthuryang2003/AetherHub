'use client';

import {ArrowRight, Download, Link2, Monitor, Play} from 'lucide-react';
import Link from 'next/link';
import {useEffect, useState} from 'react';
import {cookieSession} from './api-client';
import type {SessionPhase} from './cookie-session';
import {windowsReleaseFor, windowsReleaseKey} from './windows-download-policy';
import {WindowsDownloadCard} from './windows-node-download';
import './v2-download.css';

function DesktopIllustration() {
  return <figure className="av-desktop-illustration">
    <img src="/windows-pairing-preview.png" width={630} height={900} alt="Windows 客户端等待网页确认设备授权的界面"/>
    <figcaption>Windows 内测配对界面示例，图中短码仅供演示。</figcaption>
  </figure>;
}

export function V2DownloadCenter({phase, downloads, pending, error, retry, signIn, inDevices = false}: {
  phase: SessionPhase; downloads: unknown; pending: boolean; error: boolean; retry: () => void; signIn: () => void; inDevices?: boolean;
}) {
  const [secure, setSecure] = useState<boolean | null>(null);
  useEffect(() => setSecure(window.isSecureContext), []);
  const signedIn = phase === 'signed-in';
  const release = secure && !error ? windowsReleaseFor(downloads, true, signedIn) : undefined;
  const Heading = inDevices ? 'h2' : 'h1';
  return <section className="av-download-center" aria-labelledby="av-download-title">
    <div className="av-download-hero">
      <div className="av-download-copy">
        <p className="av-download-channel"><Monitor size={16}/> Windows 客户端内测</p>
        <Heading id="av-download-title">连接你的电脑</Heading>
        <p className="av-download-intro">在自己的电脑保存 AI 对话，也可以使用显卡运行 AI 应用。</p>
        <div className="av-download-entry">
          {phase === 'restoring' ? <p role="status">正在检查登录状态…</p> : phase === 'unavailable' ? <>
            <p role="alert" className="av-error">暂时无法确认登录状态。</p>
            <button type="button" className="av-button" onClick={() => void cookieSession.restore()}>重新检查登录</button>
          </> : !signedIn ? <>
            <p>安装包仅向有资格的内测账号开放。首次注册需要管理员发出的一次性邀请码。</p>
            <button type="button" className="av-button av-primary" onClick={signIn}>登录查看内测资格 <ArrowRight size={17}/></button>
          </> : secure === false ? <p role="alert" className="av-error">请通过受信任的 HTTPS 入口下载客户端。</p> :
            error ? <><p role="alert" className="av-error">暂时无法检查内测资格和版本。</p>
              <button type="button" className="av-button" onClick={retry}>重试</button></> :
            release ? <WindowsDownloadCard key={windowsReleaseKey(release)} signedIn signIn={signIn} release={release} retry={retry}/> :
            pending || secure === null ? <p role="status">正在检查内测资格和版本…</p> : <>
              <p role="status">当前账号暂无可下载的 Windows 内测安装包。</p>
              <div className="av-actions"><button type="button" className="av-button" onClick={retry}>重新检查</button>
                <Link className="av-button" href="/dashboard">开始网页任务</Link></div>
            </>}
        </div>
      </div>
      <DesktopIllustration/>
    </div>
    {signedIn && <>
      <ol className="av-download-steps" aria-label="连接电脑的三个步骤">
        <li><Download size={20}/><div><h3>1. 安装</h3><p>打开已校验的安装包，阅读条款并完成本机安装。</p></div></li>
        <li><Link2 size={20}/><div><h3>2. 授权</h3><p>在客户端取得短码，<Link href={inDevices ? '#node-pair-title' : '/?node=pair'}>到网页核对并授权</Link>。</p></div></li>
        <li><Play size={20}/><div><h3>3. 使用</h3><p>在客户端启动设备，通过所需的环境检测后回到原任务。</p></div></li>
      </ol>
      <section className="av-download-faq" id="device-help" aria-labelledby="av-download-faq-title">
        <h2 id="av-download-faq-title">常见问题</h2>
        <details><summary>电脑需要满足什么条件？</summary><p>安装包适用于 Windows x64。基础版无需独立显卡。数字人需要 NVIDIA 显卡并通过客户端的 CUDA 和语音自检。</p></details>
        <details><summary>下载之后在哪里打开安装包？</summary><p>在浏览器的下载记录中找到安装程序。打开后，按本机安装器提示完成安装，再启动 AetherHub 进行授权。</p></details>
        <details><summary>配对码过期了怎么办？</summary><p>回到客户端获取新配对码，再在网页核对设备名称和平台。</p></details>
        <details><summary>设备在线就可以使用聊天存储或 GPU 吗？</summary><p>在线表示平台收到有效心跳。聊天存储需启用并指定主电脑，GPU 需通过应用要求的环境检测。在设备中心查看已上报的能力。</p></details>
      </section>
    </>}
  </section>;
}
