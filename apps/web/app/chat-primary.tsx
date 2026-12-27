'use client';

import Link from 'next/link';
import {Monitor, RefreshCw} from 'lucide-react';
import {createContext, useCallback, useContext, useEffect, useRef, useState} from 'react';
import {ApiError} from './api-client';
import {chatApi} from './v2-chat-client';
import {availablePrimary, eligiblePrimary, primaryLabels, type PrimaryDevice} from './v2-chat-policy';
import type {PairedNode} from './node-client';

type PrimaryView = {
  device?: PrimaryDevice;
  lastBinding?: string | null;
  error: boolean;
  checking: boolean;
  change?: boolean;
  generation: number;
};
const initialView = {error: false, checking: false, generation: 0};
const bindingChannel = 'aether-chat-primary-v1';

export function usePrimaryController(actor: string | undefined, pathname: string) {
  const [view, setView] = useState<PrimaryView>(initialView);
  const current = useRef<PrimaryView>(initialView);
  const lifetime = useRef<AbortController | null>(null);
  const pending = useRef<{controller: AbortController; task: Promise<PrimaryDevice | undefined>} | null>(null);
  const mutation = useRef(false);
  const channel = useRef<BroadcastChannel | null>(null);
  const previous = useRef<string | null | undefined>(undefined);
  const bindingSignal = useRef(new AbortController());
  const historyAccess = useRef(new AbortController());
  const clearHistoryAccess = useCallback(() => {
    historyAccess.current.abort();
    historyAccess.current = new AbortController();
  }, []);

  const publish = useCallback((patch: Partial<PrimaryView>) => {
    const next = {...current.current, ...patch};
    if (availablePrimary(current.current.device) !== availablePrimary(next.device)) clearHistoryAccess();
    if (next.device) next.lastBinding = next.device.node_id;
    if (next.device && previous.current !== next.device.node_id) {
      // An initial unbound page can explicitly save a temporary chat after its first binding.
      if (previous.current) {
        bindingSignal.current.abort();
        bindingSignal.current = new AbortController();
        next.generation++;
      }
      previous.current = next.device.node_id;
    }
    current.current = next;
    setView(next);
  }, [clearHistoryAccess]);

  const refresh = useCallback(() => {
    const scope = lifetime.current;
    if (!actor || !scope || scope.signal.aborted || mutation.current) return Promise.resolve(undefined);
    if (pending.current) return pending.current.task;
    const controller = new AbortController();
    const signal = AbortSignal.any([scope.signal, controller.signal]);
    publish({checking: true});
    const task = chatApi.primary(signal)
      .then(device => {
        if (signal.aborted) return;
        publish({device, error: false});
        return device;
      })
      .catch(() => {if (!signal.aborted) publish({device: undefined, error: true}); return undefined;})
      .finally(() => {
        if (pending.current?.controller === controller) {
          pending.current = null;
          if (!signal.aborted) publish({checking: false});
        }
      });
    pending.current = {controller, task};
    return task;
  }, [actor, publish]);

  useEffect(() => {
    if (!actor) return;
    const scope = new AbortController();
    lifetime.current = scope;
    let timer: ReturnType<typeof setTimeout>;
    let check = 0;
    const tick = async () => {
      const sequence = ++check;
      clearTimeout(timer);
      if (!document.hidden && navigator.onLine) await refresh();
      if (!scope.signal.aborted && sequence === check) timer = setTimeout(() => void tick(), 15000);
    };
    const visible = () => {if (!document.hidden) void tick();};
    const lock = () => {
      pending.current?.controller.abort();
      pending.current = null;
      publish({device: undefined, checking: false, error: true});
    };
    const invalidate = () => {lock(); void tick();};
    const hide = (event: PageTransitionEvent) => {if (event.persisted) lock();};
    if (typeof BroadcastChannel === 'function') {
      channel.current = new BroadcastChannel(bindingChannel);
      channel.current.onmessage = invalidate;
    }
    void tick();
    document.addEventListener('visibilitychange', visible);
    window.addEventListener('focus', visible);
    window.addEventListener('pageshow', visible);
    window.addEventListener('pagehide', hide);
    window.addEventListener('offline', lock);
    window.addEventListener('online', visible);
    return () => {
      scope.abort();
      pending.current = null;
      channel.current?.close();
      channel.current = null;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', visible);
      window.removeEventListener('focus', visible);
      window.removeEventListener('pageshow', visible);
      window.removeEventListener('pagehide', hide);
      window.removeEventListener('offline', lock);
      window.removeEventListener('online', visible);
    };
  }, [actor, publish, refresh]);

  useEffect(() => {
    if (actor && !document.hidden) void refresh();
  }, [actor, pathname, refresh]);

  const change = async (node: string | null) => {
    const scope = lifetime.current;
    if (!scope || scope.signal.aborted || mutation.current) return false;
    mutation.current = true;
    pending.current?.controller.abort();
    pending.current = null;
    publish({device: undefined, change: true, checking: true});
    try {
      if (node) await chatApi.select(node, scope.signal);
      else await chatApi.unbind(scope.signal);
      return !scope.signal.aborted;
    } finally {
      mutation.current = false;
      if (!scope.signal.aborted) {
        publish({change: false});
        channel.current?.postMessage(null);
        await refresh();
      }
    }
  };

  const recheckHistory = useCallback(() => {
    clearHistoryAccess();
    void refresh();
  }, [clearHistoryAccess, refresh]);

  const recheckBinding = () => {
    pending.current?.controller.abort();
    pending.current = null;
    publish({device: undefined});
    channel.current?.postMessage(null);
    void refresh();
  };

  return {view, refresh, change, current, bindingSignal, historyAccess, recheckHistory, recheckBinding};
}

export const PrimaryContext = createContext<(ReturnType<typeof usePrimaryController> & {deviceName?: string}) | null>(null);

export function usePrimary() {
  const value = useContext(PrimaryContext);
  if (!value) throw new Error('Primary device provider missing');
  return value;
}

export function primarySummary(view: PrimaryView) {
  if (view.device?.status === 'available' && !view.device.guarded) return '主电脑在线 · 聊天保护尚未就绪';
  if (view.device) return primaryLabels[view.device.status];
  return view.error ? '暂时无法确认主电脑状态' : '正在核对主电脑…';
}

export function PrimaryBar() {
  const {view, refresh, deviceName} = usePrimary();
  const available = view.device?.status === 'available' && view.device.guarded;
  return <div className="av-chat-primary">
    <span className={available ? 'av-chat-online' : ''}><Monitor size={18} aria-hidden="true"/><span role="status">{deviceName ? deviceName + ' · ' : ''}{primarySummary(view)}</span></span>
    <div className="av-chat-actions">
      <button type="button" className="av-icon" aria-label="刷新主电脑状态" disabled={view.checking} onClick={() => void refresh()}><RefreshCw size={17}/></button>
      <Link className="av-button" href="/dashboard/devices" target="_blank" rel="noopener">管理主电脑<span className="av-chat-sr">（新标签页）</span></Link>
    </div>
  </div>;
}

export function PrimarySettings({devices}: {devices: PairedNode[] | null | undefined}) {
  const {view, refresh, change} = usePrimary();
  const [selection, select] = useState('');
  const [confirming, confirm] = useState(false);
  const [cancelBinding, setCancelBinding] = useState(false);
  const [notice, setNotice] = useState('');
  const eligible = devices?.filter(eligiblePrimary) ?? [];
  const bound = view.device?.node_id;
  const name = devices?.find(node => node.id === bound)?.name;
  const valid = eligible.some(node => node.id === selection) && selection !== bound;

  async function apply() {
    if (!view.device || (!cancelBinding && !valid)) return;
    setNotice('');
    confirm(false);
    try {
      if (await change(cancelBinding ? null : selection)) {
        select('');
        setNotice(cancelBinding ? '已取消主电脑。历史保留在原电脑。' : '已更新主电脑。');
      }
    } catch (error) {
      setNotice(error instanceof ApiError && error.code === 'chat_device_not_eligible'
        ? '设备已不符合条件，请在客户端启用聊天存储并保持在线。'
        : '未收到主电脑设置确认，请核对当前状态后再操作。');
    }
  }

  return <section className="av-card av-primary-settings" aria-labelledby="av-primary-title">
    <h2 id="av-primary-title">聊天主电脑</h2>
    <p role="status">{name ? <strong>{name} · </strong> : null}{primarySummary(view)}</p>
    <p className="av-muted">在 Windows 客户端主动启用聊天存储并保持在线，然后在这里指定一台电脑。普通电脑无需 GPU。暂停客户端会同时停止计算和聊天历史访问。</p>
    <label>可用的 Windows 电脑
      <select value={selection} disabled={view.change || confirming || !view.device || !eligible.length} onChange={event => select(event.target.value)}>
        <option value="">选择设备</option>
        {eligible.map(node => <option key={node.id} value={node.id}>{node.name}{node.id === bound ? '（当前主电脑）' : ''}</option>)}
      </select>
    </label>
    {!eligible.length && <p className="av-muted">{devices == null ? '正在等待设备状态。' : '当前没有在线且已启用聊天存储的 Windows 设备。'}</p>}
    {!confirming && <div className="av-chat-actions">
      <button className="av-button av-primary" disabled={!valid || view.change || !view.device} onClick={() => {setCancelBinding(false); confirm(true);}}>{bound ? '更换主电脑' : '设为主电脑'}</button>
      {bound && <button className="av-button" disabled={view.change} onClick={() => {setCancelBinding(true); confirm(true);}}>取消主电脑</button>}
      <button className="av-button" disabled={view.checking} onClick={() => void refresh()}>核对主电脑</button>
    </div>}
    {confirming && <div className="av-chat-warning">
      <p>{cancelBinding ? '确认取消主电脑？' : `确认指定「${eligible.find(node => node.id === selection)?.name ?? '所选设备'}」？`}更换或取消后，历史仍保留在原电脑。</p>
      <div className="av-chat-actions"><button className="av-button" onClick={() => confirm(false)}>返回</button>
        <button className="av-button av-primary" disabled={!view.device || !cancelBinding && !valid} onClick={() => void apply()}>{cancelBinding ? '确认取消主电脑' : '确认指定主电脑'}</button></div>
    </div>}
    {notice && <p role="status">{notice}</p>}
  </section>;
}
