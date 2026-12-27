'use client';

import {Bot, Boxes, ChevronDown, ChevronLeft, ChevronRight, Clock3, LayoutGrid, Menu, Monitor, Plus, Settings2, Sparkles, UserRound, Wallet, X} from 'lucide-react';
import Link from 'next/link';
import {usePathname} from 'next/navigation';
import {createContext, useCallback, useContext, useEffect, useId, useRef, useState, type ReactNode} from 'react';
import {cookieSession, displayPoints, type Run} from './api-client';
import type {AppSessionView} from './app-session-client';
import {nodeApi, type PairedNode} from './node-client';
import {PrimaryContext, primarySummary, usePrimaryController} from './chat-primary';
import {RecentChatNavigation, RecentChats} from './recent-chat';
import {Brand} from './v2-home';
import {recentStatus, releaseStatus, useRecentActivity} from './v2-data';
import {useV2Session} from './v2-session';
import type {Assistant} from './v2-chat-policy';
import {taskAppName} from './v2-workflow-policy';
import type {Draft} from './workbench';

const navigation = [
  {path: '/dashboard', label: '新任务', icon: Plus},
  {path: '/dashboard/chat/gpt', label: 'GPT', icon: Bot},
  {path: '/dashboard/chat/gemini', label: 'Gemini', icon: Sparkles},
  {path: '/dashboard/my-apps', label: '我的应用', icon: Boxes},
  {path: '/dashboard/runs', label: '运行记录', icon: Clock3},
];
const settingsNav = [
  {path: '/dashboard/devices', label: '设备中心', icon: Monitor},
  {path: '/dashboard/models', label: '模型服务', icon: Settings2},
  {path: '/dashboard/wallet', label: '积分与账单', icon: Wallet},
  {path: '/dashboard/account', label: '账户设置', icon: UserRound},
];

export type TemplateAttempt = {
  submission?: {instanceId: string; key: string};
  run?: Run;
  pending: boolean;
  uncertain?: boolean;
  message?: string;
};

function useConsoleData() {
  const [query, setQuery] = useState('');
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [attempts, setAttempts] = useState<Record<string, TemplateAttempt>>({});
  const [revision, setRevision] = useState(0);
  const [deviceItems, reportDevices] = useState<PairedNode[] | null>();
  const [gpuReadsDevices, setGpuReadsDevices] = useState(false);
  const pendingChatRef = useRef<{assistant: Assistant; prompt: string} | null>(null);
  const records = useRef<AppSessionView[]>([]);
  const operations = useRef(new Map<string, AbortController>());
  useEffect(() => {
    const abort = () => {
      for (const operation of operations.current.values()) operation.abort();
      operations.current.clear();
      pendingChatRef.current = null;
    };
    const actor = cookieSession.actor();
    const stopWatching = cookieSession.subscribe(() => {
      if (cookieSession.actor() !== actor) abort();
    });
    return () => {stopWatching(); abort();};
  }, []);
  const stageChatPrompt = useCallback((assistant: Assistant, prompt: string) => {
    pendingChatRef.current = {assistant, prompt};
  }, []);
  const consumeChatPrompt = useCallback((assistant: Assistant) => {
    const staged = pendingChatRef.current;
    if (!staged || staged.assistant !== assistant) return undefined;
    pendingChatRef.current = null;
    return staged.prompt;
  }, []);
  return {
    query, setQuery, drafts, records, attempts, operations, revision, deviceItems, reportDevices, gpuReadsDevices, setGpuReadsDevices,
    stageChatPrompt, consumeChatPrompt,
    putDraft: (id: string, draft: Draft | ((current: Draft | undefined) => Draft)) => setDrafts(values =>
      ({...values, [id]: typeof draft === 'function' ? draft(values[id]) : draft})),
    putAttempt: (id: string, attempt: TemplateAttempt) => setAttempts(values => ({...values, [id]: attempt})),
    changedRuns: () => {setRevision(value => value + 1); void cookieSession.check();},
  };
}

const ConsoleContext = createContext<(ReturnType<typeof useConsoleData> & {recent: ReturnType<typeof useRecentActivity>}) | null>(null);
const MarketContext = createContext<{
  filter: {query: string; category: string};
  setFilter: (filter: {query: string; category: string}) => void;
  scroll: React.RefObject<number>;
} | null>(null);

export function useConsole() {
  const state = useContext(ConsoleContext);
  if (!state) throw new Error('Console layout missing');
  return state;
}

export function useMarketPosition() {
  const state = useContext(MarketContext);
  if (!state) throw new Error('Market layout missing');
  return state;
}

export function ConsoleLayout({children}: {children: ReactNode}) {
  const {actor} = useV2Session();
  const [compact, setCompact] = useState(false);
  return <ActorConsole key={actor ?? 'guest'} compact={compact} toggle={() => setCompact(value => !value)}>{children}</ActorConsole>;
}

function ActorConsole({children, compact, toggle}: {children: ReactNode; compact: boolean; toggle: () => void}) {
  const data = useConsoleData();
  const pathname = usePathname();
  const {session, actor, phase, signIn} = useV2Session();
  const primary = usePrimaryController(actor, pathname);
  const [filter, setFilter] = useState({query: '', category: 'all'});
  const scroll = useRef(0);
  const [mobile, setMobile] = useState(false);
  const [desktopNav, setDesktopNav] = useState(false);
  const inSettings = settingsNav.some(item => pathname === item.path || pathname.startsWith(`${item.path}/`));
  const [settingsOpen, setSettingsOpen] = useState(inSettings);
  const settingsPanelId = useId();
  const drawer = useRef<HTMLDialogElement>(null);
  const recent = useRecentActivity(actor, data.revision);
  const {deviceItems, reportDevices, gpuReadsDevices} = data;
  const readsInWorkspace = pathname === '/dashboard/devices' || gpuReadsDevices;

  useEffect(() => {
    if (inSettings) setSettingsOpen(true);
  }, [inSettings]);

  useEffect(() => {
    if (!actor || readsInWorkspace) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let pending = false;
    const refresh = async () => {
      if (pending || controller.signal.aborted) return;
      pending = true;
      if (!document.hidden) try {
        const value = await nodeApi.list(AbortSignal.any([controller.signal, AbortSignal.timeout(12000)]));
        if (!controller.signal.aborted) reportDevices(Array.isArray(value?.items) ? value.items : null);
      } catch {if (!controller.signal.aborted) reportDevices(null);}
      pending = false;
      if (!controller.signal.aborted) timer = setTimeout(() => void refresh(), 30000);
    };
    const visible = () => {if (!document.hidden) {clearTimeout(timer); void refresh();}};
    void refresh();
    document.addEventListener('visibilitychange', visible);
    return () => {controller.abort(); clearTimeout(timer); document.removeEventListener('visibilitychange', visible);};
  }, [actor, readsInWorkspace, reportDevices]);
  useEffect(() => {setMobile(false);}, [pathname]);
  useEffect(() => {
    const element = drawer.current;
    if (mobile && element && !element.open) element.showModal();
    if (!mobile && element?.open) element.close();
  }, [mobile]);
  useEffect(() => {
    const desktop = matchMedia('(min-width: 768px)');
    const sync = () => {
      setDesktopNav(desktop.matches);
      if (desktop.matches) setMobile(false);
    };
    sync();
    desktop.addEventListener('change', sync);
    return () => desktop.removeEventListener('change', sync);
  }, []);

  const links = (items: Array<{path: string; match?: string; label: string; icon: typeof Plus}>) => items.map(({path, match, label, icon: Icon}) => {
    const prefix = match ?? path;
    const current = pathname === path || (prefix !== '/dashboard' && (pathname === prefix || pathname.startsWith(`${prefix}/`)));
    return <Link key={path} href={path} className="av-nav-link" aria-current={current ? 'page' : undefined}
      scroll={path === '/dashboard/market' ? false : undefined}
      onClick={() => setMobile(false)} aria-label={label} title={label}><Icon size={18} aria-hidden="true"/><span>{label}</span></Link>;
  });
  const devices = deviceItems?.filter(item => ['online', 'offline', 'paused'].includes(item?.status?.toLowerCase()));
  const online = devices?.filter(item => item.status.toLowerCase() === 'online').length ?? 0;
  const deviceName = deviceItems?.find(item => item.id === primary.view.device?.node_id)?.name;
  const devicesSummary = deviceItems === undefined ? '正在检查设备…' : deviceItems === null ? '设备状态暂不可用' :
    devices?.length ? `${devices.length} 台设备 · ${online} 台在线` : '尚未连接设备';
  const primaryOnline = primary.view.device?.status === 'available' && primary.view.device.guarded;
  const deviceSummary = pathname.startsWith('/dashboard/chat') || primary.view.device?.node_id ? primarySummary(primary.view) : devicesSummary;
  const isOnline = pathname.startsWith('/dashboard/chat') || primary.view.device?.node_id ? primaryOnline : online > 0;
  const seenRecent = new Set<string>();
  const recentTasks = (recent.data?.items ?? []).filter(item => {
    const key = item.kind + item.id;
    if (seenRecent.has(key)) return false;
    seenRecent.add(key);
    return true;
  });

  const nav = (mobileNav = false) => <>
    <div className="av-sidebar-head">
      <Brand/>
      <button className="av-icon" type="button" onClick={mobileNav ? () => setMobile(false) : toggle}
        aria-label={mobileNav ? '关闭导航' : compact ? '展开侧栏' : '收起侧栏'}>
        {mobileNav ? <X size={18}/> : compact ? <ChevronRight size={18}/> : <ChevronLeft size={18}/>}
      </button>
    </div>
    {actor && <Link href="/dashboard/devices" className="av-sidebar-devices" title={deviceSummary} aria-label={`设备状态 · ${deviceSummary}`}
      onClick={() => setMobile(false)}>
      <span className={`av-status-dot${isOnline ? ' av-online' : ''}`} aria-hidden="true"/>
      <Monitor size={17} aria-hidden="true"/>
      <span>{deviceSummary}</span>
    </Link>}
    <nav className="av-nav" aria-label="工作区">{links(navigation)}</nav>
    {actor && <div className="av-recent">
      {((mobileNav && mobile) || (!mobileNav && desktopNav && !compact)) &&
        <RecentChats key={pathname} onNavigate={() => setMobile(false)}/>}
      <section aria-label="最近任务">
        <h2>最近任务</h2>
        {recent.pending && <p role="status">正在读取…</p>}
        {recent.error && <button type="button" onClick={recent.reload}>重新读取</button>}
        {recent.data && recentTasks.length === 0 && <p>还没有任务</p>}
        {recentTasks.map(item => <Link key={item.kind + item.id} href={item.kind === 'run'
          ? `/dashboard/runs/${encodeURIComponent(item.id)}` : `/dashboard/runs#${encodeURIComponent(item.id)}`} onClick={() => setMobile(false)}>
          <span>{item.title ?? taskAppName(item.app_id)}</span>
          <small>{item.kind === 'device_session' ? releaseStatus(item) : recentStatus(item)}</small>
        </Link>)}
      </section>
    </div>}
    <nav className="av-nav av-nav-footer" aria-label="应用与账户">
      <Link href="/dashboard/market" className="av-nav-link" aria-current={pathname === '/dashboard/market' ? 'page' : undefined}
        scroll={false} onClick={() => setMobile(false)} aria-label="应用市场" title="应用市场">
        <LayoutGrid size={18} aria-hidden="true"/><span>应用市场</span>
      </Link>
      {compact && !mobileNav ? <Link href="/dashboard/account" className="av-nav-link" aria-current={inSettings ? 'page' : undefined}
        aria-label="设置与账户" title="设置与账户"><Settings2 size={18} aria-hidden="true"/><span>设置与账户</span></Link> : <>
        <button type="button" className="av-nav-link av-settings-toggle" aria-expanded={settingsOpen} aria-controls={settingsPanelId}
          onClick={() => setSettingsOpen(open => !open)}>
          <Settings2 size={18} aria-hidden="true"/><span>设置与账户</span><ChevronDown size={15} aria-hidden="true"/>
        </button>
        <div id={settingsPanelId} className="av-settings-menu" hidden={!settingsOpen}>
          {links(settingsNav)}
        </div>
      </>}
    </nav>
  </>;

  return <PrimaryContext.Provider value={{...primary, deviceName}}><RecentChatNavigation><MarketContext.Provider value={{filter, setFilter, scroll}}><ConsoleContext.Provider value={{...data, recent}}><div className={`av-console${compact ? ' av-compact' : ''}`}>
    <aside className="av-sidebar">{nav()}</aside>
    <dialog className="av-mobile-nav" ref={drawer} aria-label="工作区导航"
      onCancel={event => {event.preventDefault(); setMobile(false);}}>{nav(true)}</dialog>
    <div className="av-main">
      <header className="av-top">
        <button className="av-icon av-menu" aria-label="打开导航" aria-expanded={mobile} onClick={() => setMobile(true)}><Menu size={22}/></button>
        <Link className="av-mobile-brand" href="/">AetherHub</Link>
        {session ? <Link className="av-button" href="/dashboard/wallet"><Wallet size={16}/> {displayPoints(session.available_points, session.precision?.available_minor)}</Link> :
          phase === 'restoring' ? <span className="av-muted av-restoring" role="status">恢复会话…</span> :
          phase === 'unavailable' ? <button className="av-button" onClick={() => void cookieSession.restore()}>重试恢复登录</button> :
          <button className="av-button" onClick={() => signIn(() => {})}>登录</button>}
      </header>
      <main id="workspace">{children}</main>
    </div>
  </div></ConsoleContext.Provider></MarketContext.Provider></RecentChatNavigation></PrimaryContext.Provider>;
}
