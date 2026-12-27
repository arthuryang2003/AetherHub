'use client';

import {ArrowRight, Check, Cpu, Download, FileText, HardDrive, HelpCircle, Layers, MessageSquare, Monitor, Orbit, Pause, Play, ShieldCheck, Sparkles, Wallet} from 'lucide-react';
import Link from 'next/link';
import {useSearchParams} from 'next/navigation';
import {Suspense, useEffect, useRef, useState, type KeyboardEvent} from 'react';
import {displayPoints} from './api-client';
import type {NodeCapabilities} from './node-client';
import {NodeWorkspace} from './node-workspace';
import {useResource} from './v2-data';
import {V2DownloadCenter} from './v2-download';
import {useV2Session} from './v2-session';

const scenes = [
  {
    label: 'GPT / Gemini', icon: MessageSquare, prompt: '对比 GPT 与 Gemini 的适用场景，并帮我拆解本周新品上线清单。',
    steps: ['选择个人模型或平台供给', '保留多轮对话与代码渲染', '按需保存至主电脑本地历史'],
    heading: '新品上线拆解（示例）',
    lines: ['周一 · 确认商品核心卖点与目标人群', '周三 · 完成详情页文案、CSV 价格核对与检索校验', '周五 · 灰度上线并整理首日反馈'],
    href: '/dashboard/chat/gpt',
    cta: '打开 GPT / Gemini',
  },
  {
    label: '普通 CPU 应用', icon: FileText, prompt: '为一款 500 mL 户外水杯写一段上架文案，重点突出单手开盖与便携。',
    steps: ['识别商品卖点与规格', '整理高转化标题与正文', '无需 GPU，站内直接生成结果'],
    heading: '轻装出发，随手补水（示例）',
    lines: ['500 mL 容量，从日常通勤到短途徒步都刚刚好。', '单手按压开盖，拧紧防漏放包；支持商品文案、CSV 分析与知识检索。'],
    href: '/dashboard/apps/copywriter?example=1',
    cta: '试用商品文案',
  },
  {
    label: '本机电脑连接', icon: Monitor, prompt: '将这段会议纪要交给我已配对的 Windows 电脑，在本地完成文本摘要。',
    steps: ['核对本机在线心跳与配对授权', '仅向本人设备派发固定 CPU 任务', '结果回传浏览器，不回退云端'],
    heading: '本地文本摘要回执（示例）',
    lines: ['执行设备：我的工作电脑（Windows x64 · 无需 CUDA）', '摘要要点：核心链路已收敛为登录注册、真实模型对话与纯 CPU 本地执行。'],
    href: '/download',
    cta: '连接我的电脑',
  },
];

const pillars = [
  {
    icon: Sparkles,
    eyebrow: '01 / AI CHAT',
    title: '自主选择 GPT 与 Gemini',
    desc: '支持绑定个人 API Key 与多轮上下文对话，支持 Markdown 代码高亮与一键复制；未安装客户端时也可直接开启浏览器临时对话。',
    href: '/dashboard/chat/gpt',
    cta: '打开 GPT / Gemini',
  },
  {
    icon: Cpu,
    eyebrow: '02 / CPU APPS',
    title: '开箱即用的普通 CPU 应用',
    desc: '内置商品文案、CSV 数据洞察、知识检索摘要等常用工具，不依赖显卡或外部模型 Key，提交即可在工作台核对并复用历史输入。',
    href: '/dashboard/market',
    cta: '浏览应用市场',
  },
  {
    icon: HardDrive,
    eyebrow: '03 / LOCAL AGENT',
    title: '普通电脑即连即用',
    desc: '轻量 Windows 客户端仅通过安全配对码接入，无需安装 CUDA，即可在本机执行本地文本摘要并将聊天历史加密保存在你自己的主电脑上。',
    href: '/download',
    cta: '下载与配对指引',
  },
];

const workflows = [
  {
    badge: '工作流示例 A · 平台与个人模型',
    title: '从一句话需求到多轮 AI 对话与文案交付',
    input: '用户输入：给 500 mL 户外水杯整理三个差异化卖点，并生成一份上架检查清单。',
    process: '在统一工作台直接进入 GPT / Gemini 对话，或按需调用商品文案 / CSV 分析模板。',
    output: '获得可复制的 Markdown 交付物与可追溯运行记录；个人模型不扣除平台积分。',
    href: '/dashboard',
    cta: '进入工作台',
  },
  {
    badge: '工作流示例 B · 本机 CPU 节点',
    title: '普通 Windows 电脑本地摘要与私密历史留存',
    input: '用户输入：粘贴一段内部会议记录，指定已配对的本机节点执行 cpu-summary-v1。',
    process: '浏览器核验设备在线状态后派发固定协议任务，客户端在本地 CPU 完成处理。',
    output: '摘要原文回传页面，聊天记录按主电脑协议保存在本机，可随时暂停或解绑设备。',
    href: '/dashboard/devices',
    cta: '查看设备中心',
  },
];

const faqs = [
  {
    q: '没有独立显卡或 CUDA 环境也能使用 AetherHub 吗？',
    a: '可以。GPT / Gemini 对话、商品文案、CSV 分析、知识检索以及本机 CPU 文本摘要均不依赖 CUDA 或独立显卡。',
  },
  {
    q: '未安装本地客户端时能正常登录和对话吗？',
    a: '可以。完成邮箱验证码登录即可在浏览器中使用临时对话与站内应用；连接本机主电脑后可开启本地历史保存与本机任务。',
  },
  {
    q: '个人 API Key 和平台积分如何区分？',
    a: '个人 API Key 仅用于你主动选择的个人模型服务，平台不扣除积分，绝不会在未经确认的情况下自动切换至收费模型。',
  },
  {
    q: '如何随时停止任务或断开自己的电脑？',
    a: '在设备中心可随时解绑已配对设备，也可在 Windows 客户端一键暂停；设备离线或暂停后平台立即停止派发本机任务。',
  },
];

export function V2Home() {
  const [pair, setPair] = useState(false);
  return <>
    <Suspense fallback={null}><PairRoute change={setPair}/></Suspense>
    {pair ? <DownloadPage pair/> : <Landing/>}
  </>;
}

function PairRoute({change}: {change: (pair: boolean) => void}) {
  const pair = useSearchParams().get('node') === 'pair';
  useEffect(() => change(pair), [change, pair]);
  return null;
}

export function Brand() {
  return <Link href="/" className="av-brand" aria-label="AetherHub 官网"><Orbit size={23} aria-hidden="true"/> <span>AetherHub</span></Link>;
}

function SiteHeader({returnHere = false}: {returnHere?: boolean}) {
  const {session, phase, signIn} = useV2Session();
  const [scrolled, setScrolled] = useState(false);
  useEffect(() => {
    const update = () => setScrolled(window.scrollY > 24);
    update();
    window.addEventListener('scroll', update, {passive: true});
    return () => window.removeEventListener('scroll', update);
  }, []);
  return <header className={`av-site-header${scrolled ? ' av-solid' : ''}`}><div>
    <Brand/>
    <nav aria-label="官网导航">
      <Link href="/dashboard/market">应用市场</Link>
      <Link href="/dashboard/chat/gpt">GPT · Gemini</Link>
      <Link href="/download">客户端</Link>
      <Link href="/dashboard/models">模型服务</Link>
      <Link href={session ? '/download#device-help' : '/#faq'}>帮助</Link>
    </nav>
    <div className="av-site-actions">
      {session ? <>
        <Link className="av-site-points" href="/dashboard/wallet" aria-label="查看积分余额"><Wallet size={15} aria-hidden="true"/> {displayPoints(session.available_points, session.precision?.available_minor)}</Link>
        <Link className="av-button av-primary-subtle" href="/dashboard">控制台</Link>
      </> : phase === 'restoring' ? <span className="av-muted av-restoring" role="status">恢复会话…</span> :
        <button className="av-button" onClick={() => signIn(returnHere ? () => {} : undefined)}>登录</button>}
    </div>
  </div></header>;
}

function Landing() {
  const {session, signIn} = useV2Session();
  const motion = useMotion();
  return <div className="av-site">
    <SiteHeader/>
    <main>
      <section className="av-hero" aria-labelledby="av-hero-title">
        <Aurora active={motion}/>
        <p className="av-eyebrow">AGENT WORKSPACE &amp; LOCAL NODES</p>
        <h1 id="av-hero-title">一台电脑，<br/><span>一支 AI 团队。</span></h1>
        <p className="av-tagline">在浏览器直接与 GPT、Gemini 对话，运行普通 CPU 应用，并用自己的电脑扩展本地执行与历史留存。</p>
        <div className="av-actions av-hero-actions">
          {session ? <Link className="av-button av-primary" href="/dashboard">进入工作台 <ArrowRight size={17}/></Link> :
            <button className="av-button av-primary" onClick={() => signIn()}>开始第一个任务 <ArrowRight size={17}/></button>}
          <Link className="av-button" href="/dashboard/market">浏览应用市场</Link>
        </div>
        <Link href="/download" className="av-connect"><Download size={16}/> 连接我的电脑 <ArrowRight size={14}/></Link>
        <SceneDemo motion={motion}/>
      </section>

      <section className="av-section" aria-labelledby="av-pillars-title">
        <div className="av-section-head">
          <p className="av-eyebrow">CORE CAPABILITIES</p>
          <h2 id="av-pillars-title">对话、应用与本机执行，收口在同一工作台</h2>
          <p className="av-muted">从模型问答到日常表格与文本处理，无需在多个工具间来回切换。</p>
        </div>
        <div className="av-pillars">
          {pillars.map(({icon: Icon, eyebrow, title, desc, href, cta}) => <article key={eyebrow} className="av-card av-pillar-card">
            <span className="av-pillar-icon"><Icon size={20} aria-hidden="true"/></span>
            <small className="av-muted">{eyebrow}</small>
            <h3>{title}</h3>
            <p>{desc}</p>
            <Link href={href} className="av-inline-link">{cta} <ArrowRight size={14}/></Link>
          </article>)}
        </div>
      </section>

      <section className="av-section" aria-labelledby="av-workflows-title">
        <div className="av-section-head">
          <p className="av-eyebrow">WORKFLOWS · 示例说明</p>
          <h2 id="av-workflows-title">清晰边界：输入什么、在哪处理、拿到什么</h2>
          <p className="av-muted">以下为静态示例说明，实际调用均需你主动选择并确认。</p>
        </div>
        <div className="av-workflow-grid">
          {workflows.map(item => <article key={item.title} className="av-card av-workflow-card">
            <span className="av-pill">{item.badge}</span>
            <h3>{item.title}</h3>
            <dl className="av-workflow-dl">
              <div><dt>输入</dt><dd>{item.input}</dd></div>
              <div><dt>处理</dt><dd>{item.process}</dd></div>
              <div><dt>交付</dt><dd>{item.output}</dd></div>
            </dl>
            <Link href={item.href} className="av-button">{item.cta} <ArrowRight size={15}/></Link>
          </article>)}
        </div>
      </section>

      <section className="av-section" aria-labelledby="av-modes-title">
        <div className="av-section-head">
          <p className="av-eyebrow">FLEXIBLE DEPLOYMENT</p>
          <h2 id="av-modes-title">浏览器即开即用，或连接你的普通电脑</h2>
        </div>
        <div className="av-compare-grid">
          <article className="av-card av-compare-card">
            <div className="av-compare-head"><Layers size={20} aria-hidden="true"/><h3>浏览器临时模式</h3><span className="av-pill">无需安装</span></div>
            <ul className="av-check-list">
              <li><Check size={16} aria-hidden="true"/> 邮箱验证码登录，立即访问工作台</li>
              <li><Check size={16} aria-hidden="true"/> 配置个人模型，开展临时多轮对话</li>
              <li><Check size={16} aria-hidden="true"/> 运行商品文案、CSV 分析、知识检索等普通应用</li>
            </ul>
            <div className="av-actions">
              {session ? <Link className="av-button av-primary" href="/dashboard">打开工作台</Link> :
                <button className="av-button av-primary" onClick={() => signIn()}>邮箱登录体验</button>}
            </div>
          </article>
          <article className="av-card av-compare-card av-compare-highlight">
            <div className="av-compare-head"><ShieldCheck size={20} aria-hidden="true"/><h3>连接本机 Windows 电脑</h3><span className="av-pill">纯 CPU 可用</span></div>
            <ul className="av-check-list">
              <li><Check size={16} aria-hidden="true"/> 无需 CUDA 显卡，普通办公电脑即可配对上线</li>
              <li><Check size={16} aria-hidden="true"/> 聊天历史加密保存在你自己的主电脑上，刷新重登可恢复</li>
              <li><Check size={16} aria-hidden="true"/> 支持本机固定 CPU 文本摘要任务，随时暂停或解绑</li>
            </ul>
            <div className="av-actions">
              <Link className="av-button" href="/download">下载客户端与配对 <ArrowRight size={15}/></Link>
            </div>
          </article>
        </div>
      </section>

      <section className="av-section" id="faq" aria-labelledby="av-faq-title">
        <div className="av-section-head">
          <p className="av-eyebrow">FAQ</p>
          <h2 id="av-faq-title">常见问题</h2>
        </div>
        <div className="av-faq-grid">
          {faqs.map(({q, a}) => <article key={q} className="av-card av-faq-card">
            <h3><HelpCircle size={17} aria-hidden="true"/> {q}</h3>
            <p>{a}</p>
          </article>)}
        </div>
      </section>

      <section className="av-section av-cta-band" aria-labelledby="av-cta-title">
        <div className="av-card av-cta-card">
          <p className="av-eyebrow">GET STARTED</p>
          <h2 id="av-cta-title">准备好把常用 AI 任务收进一个工作台了吗？</h2>
          <p className="av-muted">内测期间新用户持邀请码通过邮箱验证码注册，老用户直接收码登录。</p>
          <div className="av-actions av-hero-actions">
            {session ? <Link className="av-button av-primary" href="/dashboard">进入控制台 <ArrowRight size={17}/></Link> :
              <button className="av-button av-primary" onClick={() => signIn()}>开始第一个任务 <ArrowRight size={17}/></button>}
            <Link className="av-button" href="/dashboard/market">浏览应用市场</Link>
            <Link className="av-button" href="/download">连接我的电脑</Link>
          </div>
        </div>
      </section>
    </main>
    <footer className="av-site-footer"><div>
      <Brand/>
      <p className="av-muted">AetherHub 2.0 · 统一 AI 对话、普通 CPU 应用与本机节点工作台</p>
      <nav aria-label="页脚链接">
        <Link href="/dashboard">工作台</Link>
        <Link href="/dashboard/chat/gpt">GPT · Gemini</Link>
        <Link href="/dashboard/market">应用市场</Link>
        <Link href="/download">客户端下载</Link>
      </nav>
    </div></footer>
  </div>;
}

function useMotion() {
  const [motion, setMotion] = useState(false);
  useEffect(() => {
    const query = matchMedia('(prefers-reduced-motion: reduce)');
    const update = () => setMotion(!query.matches && !document.hidden);
    update();
    query.addEventListener('change', update);
    document.addEventListener('visibilitychange', update);
    return () => {
      query.removeEventListener('change', update);
      document.removeEventListener('visibilitychange', update);
    };
  }, []);
  return motion;
}

function Aurora({active}: {active: boolean}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const elapsed = useRef(0);
  useEffect(() => {
    const element = canvas.current;
    const context = element?.getContext('2d');
    if (!element || !context) return;
    let request = 0;
    let visible = false;
    let drawn = 0;
    const paint = (time: number) => {
      if (document.hidden) return;
      const width = element.clientWidth;
      const height = element.clientHeight;
      if (!width || !height) return;
      const ratio = Math.min(devicePixelRatio, 1.5);
      if (element.width !== Math.round(width * ratio) || element.height !== Math.round(height * ratio)) {
        element.width = Math.round(width * ratio);
        element.height = Math.round(height * ratio);
      }
      context.setTransform(ratio, 0, 0, ratio, 0, 0);
      context.clearRect(0, 0, width, height);
      const ribbons = [{period: 18, color: 'rgba(208,255,0,.23)'}, {period: 26, color: 'rgba(124,160,0,.16)'}, {period: 36, color: 'rgba(229,255,154,.13)'}];
      ribbons.forEach(({period, color}, index) => {
        const wave = time / 1000 * Math.PI * 2 / period + index * 1.5;
        const gradient = context.createLinearGradient(0, 0, width, 0);
        gradient.addColorStop(0, color);
        gradient.addColorStop(.46, 'rgba(145,183,0,.025)');
        gradient.addColorStop(1, color);
        context.strokeStyle = gradient;
        context.shadowColor = color;
        context.shadowBlur = 24;
        for (let line = 0; line < 13; line++) {
          const offset = line * 3 + index * 40;
          context.lineWidth = line % 5 ? .65 : 2;
          context.beginPath();
          context.moveTo(-30, height * .64 + offset);
          context.bezierCurveTo(width * .31, height * (.09 + .08 * Math.sin(wave)) + offset,
            width * .61, height * (.7 + .08 * Math.cos(wave)) - offset, width + 40, height * .16 + offset);
          context.stroke();
        }
      });
    };
    const tick = (time: number) => {
      if (!visible || !active || document.hidden) return;
      if (!drawn || time - drawn >= 1000 / 30) {
        elapsed.current += drawn ? Math.min(time - drawn, 100) : 0;
        drawn = time;
        paint(elapsed.current);
      }
      request = requestAnimationFrame(tick);
    };
    const intersection = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
      cancelAnimationFrame(request);
      drawn = 0;
      if (visible && active) request = requestAnimationFrame(tick);
    });
    const redraw = () => paint(elapsed.current);
    const resize = new ResizeObserver(redraw);
    intersection.observe(element);
    resize.observe(element);
    document.addEventListener('visibilitychange', redraw);
    redraw();
    return () => {
      cancelAnimationFrame(request);
      intersection.disconnect();
      resize.disconnect();
      document.removeEventListener('visibilitychange', redraw);
    };
  }, [active]);
  return <canvas className="av-aurora" ref={canvas} aria-hidden="true"/>;
}

function SceneDemo({motion}: {motion: boolean}) {
  const [index, setIndex] = useState(0);
  const [stage, setStage] = useState(4);
  const [paused, setPaused] = useState(false);
  const [hover, setHover] = useState(false);
  const [focused, setFocused] = useState(false);
  const [inView, setInView] = useState(false);
  const section = useRef<HTMLElement>(null);
  const tabs = useRef<Array<HTMLButtonElement | null>>([]);
  const scene = scenes[index];
  const playing = motion && !paused && !hover && !focused && inView;
  useEffect(() => {
    const observer = new IntersectionObserver(([entry]) => setInView(entry.isIntersecting));
    if (section.current) observer.observe(section.current);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (!playing) {
      if (!motion) setStage(4);
      return;
    }
    setStage(0);
    const t1 = window.setTimeout(() => setStage(1), 900);
    const t2 = window.setTimeout(() => setStage(2), 2100);
    const t3 = window.setTimeout(() => setStage(3), 3300);
    const t4 = window.setTimeout(() => setStage(4), 4500);
    const next = window.setTimeout(() => setIndex(value => (value + 1) % scenes.length), 10000);
    return () => {
      window.clearTimeout(t1);
      window.clearTimeout(t2);
      window.clearTimeout(t3);
      window.clearTimeout(t4);
      window.clearTimeout(next);
    };
  }, [index, playing, motion]);
  const select = (value: number) => {setIndex(value); setStage(4); setPaused(true);};
  function key(event: KeyboardEvent<HTMLButtonElement>) {
    const value = event.key === 'ArrowLeft' ? (index + scenes.length - 1) % scenes.length :
      event.key === 'ArrowRight' ? (index + 1) % scenes.length : event.key === 'Home' ? 0 : event.key === 'End' ? scenes.length - 1 : undefined;
    if (value === undefined) return;
    event.preventDefault();
    select(value);
    tabs.current[value]?.focus();
  }
  const activeStage = motion ? stage : 4;
  return <section className="av-demo" aria-label="产品演示" ref={section}
    onMouseEnter={() => setHover(true)} onMouseLeave={() => setHover(false)}
    onFocus={() => setFocused(true)} onBlur={event => {if (!event.currentTarget.contains(event.relatedTarget)) setFocused(false);}}>
    <div className="av-demo-bar">
      <div className="av-tabs" role="tablist" aria-label="演示场景">
        {scenes.map(({label, icon: Icon}, i) => <button key={label} type="button" ref={element => {tabs.current[i] = element;}}
          id={`av-scene-${i}`} aria-controls={`av-scene-panel-${i}`} aria-selected={i === index} tabIndex={i === index ? 0 : -1}
          role="tab" onClick={() => select(i)} onKeyDown={key}><Icon size={17}/> {label}</button>)}
      </div>
      <div className="av-demo-bar-meta">
        <span className="av-demo-badge">本地演示 · 示例</span>
        {motion && <button className="av-icon" aria-label={paused ? '继续演示' : '暂停演示'} onClick={() => setPaused(value => !value)}>
          {paused ? <Play size={17}/> : <Pause size={17}/>}
        </button>}
      </div>
    </div>
    {scenes.map((item, i) => <div role="tabpanel" key={item.label} id={`av-scene-panel-${i}`} aria-labelledby={`av-scene-${i}`} hidden={i !== index}>
      {i === index && <>
        <div className="av-demo-content">
          <div className="av-demo-steps"><p>{scene.prompt}</p><ol>
            {scene.steps.map((step, stepIndex) => {
              const done = activeStage >= stepIndex + 1;
              return <li key={step} className={done ? 'av-demo-step-done' : 'av-demo-step-pending'}>
                <Check size={16} aria-hidden="true"/> {step}
              </li>;
            })}
          </ol></div>
          <div className={`av-demo-result${activeStage < 4 ? ' av-demo-result-pending' : ''}`}>
            <small>本地演示 · 不触发真实调用或扣费</small>
            <h2>{scene.heading}</h2>{scene.lines.map(line => <p key={line}>{line}</p>)}
          </div>
        </div>
        <div className="av-demo-foot"><Link className="av-button av-primary" href={scene.href}>{scene.cta} <ArrowRight size={15}/></Link></div>
      </>}
    </div>)}
  </section>;
}

export function DownloadPage({pair = false}: {pair?: boolean}) {
  const {actor, session, signIn, capabilities} = useV2Session();
  return <div className="av-site av-download"><SiteHeader returnHere/><main>
    {pair ? <NodeWorkspace key={actor ?? 'guest'} signedIn={!!session} signIn={() => signIn(() => {})} showPairFirst
      ownedGPUAvailable={capabilities?.owned_gpu_available === true}/> : <DownloadForActor key={actor ?? 'guest'}/>}
  </main></div>;
}

function DownloadForActor() {
  const {phase, session, signIn} = useV2Session();
  const config = useResource<NodeCapabilities>(session ? '/nodes/capabilities' : null);
  return <V2DownloadCenter phase={phase} downloads={config.data?.downloads} pending={config.pending} error={!!config.error}
    retry={config.reload} signIn={() => signIn(() => {})}/>;
}
