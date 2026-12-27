'use client';

import {ChevronDown, History} from 'lucide-react';
import {usePathname, useRouter} from 'next/navigation';
import {createContext, useCallback, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode} from 'react';
import {primarySummary, usePrimary} from './chat-primary';
import type {ChatDraft} from './chat-session-shared';
import {chatApi, historyUnavailable} from './v2-chat-client';
import {assistants, availablePrimary, isAssistant, type Assistant, type Conversation} from './v2-chat-policy';

type Target = {assistant: Assistant; id: string; node: string; access: AbortSignal};
type Intent = Target & {from: string};
const assistantPath = (assistant: Assistant) => '/dashboard/chat/' + assistant;
const Navigation = createContext<{
  intent: Intent | null;
  consume: (intent: Intent) => void;
  drafts: Map<string, ChatDraft>;
  guard: React.RefObject<(() => boolean) | null>;
  open: (target: Target) => boolean;
} | null>(null);

export function RecentChatNavigation({children}: {children: ReactNode}) {
  const router = useRouter();
  const pathname = usePathname();
  const drafts = useRef(new Map<string, ChatDraft>());
  useEffect(() => {
    const hide = (event: PageTransitionEvent) => {if (event.persisted) drafts.current.clear();};
    window.addEventListener('pagehide', hide);
    return () => window.removeEventListener('pagehide', hide);
  }, []);
  const [intent, setIntent] = useState<Intent | null>(null);
  const guard = useRef<(() => boolean) | null>(null);
  const consume = useCallback((target: Intent) => setIntent(old => old === target ? null : old), []);

  useEffect(() => {
    if (!intent) return;
    const cancel = () => consume(intent);
    if (intent.access.aborted || (pathname !== intent.from && pathname !== assistantPath(intent.assistant))) {
      cancel();
      return;
    }
    intent.access.addEventListener('abort', cancel, {once: true});
    return () => intent.access.removeEventListener('abort', cancel);
  }, [intent, pathname, consume]);

  function open(target: Target) {
    if (target.access.aborted || guard.current?.() || hasPrivateDraft(drafts.current.get(`${target.assistant}:${target.node}`))) return false;
    setIntent({...target, from: pathname});
    const path = assistantPath(target.assistant);
    if (pathname !== path) router.push(path);
    return true;
  }

  return <Navigation.Provider value={{intent, consume, drafts: drafts.current, guard, open}}>{children}</Navigation.Provider>;
}

export function useRecentChatNavigation() {
  const value = useContext(Navigation);
  if (!value) throw new Error('Recent chat navigation missing');
  return value;
}

export function hasPrivateDraft(draft?: ChatDraft) {
  return !!(draft?.prompt || draft?.local || draft?.unwritable?.length || draft?.attempt?.unknown || draft?.pending);
}

// Only the current console owns these drafts. Never put prompts or authorizations in URLs or web storage.
export function useRememberChat(key: string, draft: ChatDraft) {
  const {drafts} = useRecentChatNavigation();
  const previous = useRef(key);
  useLayoutEffect(() => {
    if (previous.current !== key) {
      drafts.delete(previous.current);
      previous.current = key;
    }
    if (hasPrivateDraft(draft) || draft.modelKey || draft.selected || draft.temporary) drafts.set(key, draft);
    else drafts.delete(key);
  }, [draft, drafts, key]);
}

type List = {assistant: Assistant; node: string; access: AbortSignal; items: Conversation[]};

export function RecentChats({onNavigate}: {onNavigate: () => void}) {
  const {view, current, refresh, historyAccess, recheckHistory} = usePrimary();
  const {guard, open} = useRecentChatNavigation();
  const [expanded, setExpanded] = useState(false);
  const [assistant, setAssistant] = useState<Assistant | ''>('');
  const [list, setList] = useState<List>();
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const task = useRef<AbortController | null>(null);
  const panelId = useId();
  const node = availablePrimary(view.device);
  const access = historyAccess.current;
  const items = list?.assistant === assistant && list.node === node && list.access === access.signal && !access.signal.aborted ? list.items : undefined;

  useEffect(() => {
    const clear = () => {
      task.current?.abort();
      task.current = null;
      setList(undefined);
      setBusy(false);
    };
    if (access.signal.aborted) clear();
    access.signal.addEventListener('abort', clear, {once: true});
    return () => {
      access.signal.removeEventListener('abort', clear);
      task.current?.abort();
      task.current = null;
    };
  }, [access]);

  function collapse() {
    task.current?.abort();
    task.current = null;
    setBusy(false);
    setExpanded(false);
    setAssistant('');
    setList(undefined);
    setNotice('');
  }

  async function run(expectedNode: string, accessSignal: AbortSignal, action: (signal: AbortSignal) => Promise<void>) {
    if (accessSignal.aborted || availablePrimary(current.current.device) !== expectedNode) return;
    task.current?.abort();
    const controller = new AbortController();
    task.current = controller;
    const signal = AbortSignal.any([controller.signal, accessSignal]);
    setBusy(true);
    setNotice('');
    try {
      await action(signal);
    } catch (error) {
      if (signal.aborted) return;
      if (historyUnavailable(error)) recheckHistory();
      setNotice('暂时无法读取主电脑对话，请核对设备后重试。');
    } finally {
      if (task.current === controller) {
        task.current = null;
        setBusy(false);
      }
    }
  }

  function read(next: Assistant | '') {
    setAssistant(next);
    setList(undefined);
    setNotice('');
    task.current?.abort();
    task.current = null;
    setBusy(false);
    if (!next || !node) return;
    void run(node, access.signal, async signal => {
      const verified = await refresh();
      if (signal.aborted || availablePrimary(verified) !== node) return;
      const result = await chatApi.recent(next, node, signal);
      if (!signal.aborted && availablePrimary(current.current.device) === node) {
        setList({assistant: next, node, access: access.signal, items: result.items});
      }
    });
  }

  function jump(item: Conversation) {
    if (!node || task.current || !items?.includes(item)) return;
    const blocked = '当前有草稿、未保存内容或待确认操作。处理后再打开最近对话。';
    if (guard.current?.()) {
      setNotice(blocked);
      return;
    }
    void run(node, access.signal, async signal => {
      const verified = await refresh();
      if (signal.aborted || availablePrimary(verified) !== node) return;
      if (!open({assistant: item.assistant, id: item.id, node, access: access.signal})) {
        setNotice(blocked);
        return;
      }
      collapse();
      onNavigate();
    });
  }

  return <section className="av-recent-chat" aria-label="AI 助手最近对话">
    <h2><button type="button" className="av-recent-chat-trigger" aria-expanded={expanded} aria-controls={panelId}
      onClick={() => expanded ? collapse() : setExpanded(true)}>
      <History size={16} aria-hidden="true"/>最近对话<ChevronDown size={15} aria-hidden="true"/>
    </button></h2>
    <div id={panelId} hidden={!expanded}>
      {expanded && <>
        <p role="status">{node ? '从主电脑读取最近会话' : primarySummary(view)}</p>
        <label className="av-recent-chat-assistant">历史分组
          <select value={assistant} disabled={!node} onChange={event => {
            const next = event.target.value;
            read(isAssistant(next) ? next : '');
          }}>
            <option value="">请选择</option>
            {assistants.map(item => <option key={item.id} value={item.id}>{item.label}</option>)}
          </select>
        </label>
        {busy && <p role="status">{items ? '正在核对主电脑…' : '正在读取最近对话…'}</p>}
        {notice && <p role="status">{notice}</p>}
        {items?.length === 0 && <p role="status">此分组还没有会话。</p>}
        {!!items?.length && <ul>{items.map(item => <li key={item.id}>
          <button type="button" disabled={busy} onClick={() => jump(item)}>{item.title}</button>
        </li>)}</ul>}
        {node && assistant && <button className="av-recent-chat-reload" type="button" disabled={busy}
          onClick={() => read(assistant)}>{items ? '刷新最近对话' : '读取最近对话'}</button>}
      </>}
    </div>
  </section>;
}
