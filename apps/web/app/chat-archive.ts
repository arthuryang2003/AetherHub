'use client';

import {useCallback, useEffect, useRef, useState} from 'react';
import {ApiError} from './api-client';
import {chatApi, historyUnavailable} from './v2-chat-client';
import {autoChatTitle, availablePrimary, type Assistant, type ChatWrite, type Conversation, type ConversationList, type ConversationPage} from './v2-chat-policy';
import {usePrimary} from './chat-primary';
import type {ModelInferenceTurn} from './model-service-client';

export type ConversationTarget = Pick<Conversation, 'id' | 'version'>;
type Save = {kind: 'save'; node: string; target: ConversationTarget | null; turns: ModelInferenceTurn[]; saved: number; request?: ChatWrite};
type Edit = {kind: 'edit'; node: string; request: ChatWrite};
export type Pending = Save | Edit;

export type UnwritableSaveInfo = {
  target: ConversationTarget | null;
  saved: number;
  unsaved: ModelInferenceTurn[];
  code: string;
};

const id = () => crypto.randomUUID();
const code = (error: unknown) => error instanceof ApiError ? error.code : undefined;
const newList = (): ConversationList => ({items: [], next_cursor: null});

export function useChatArchive(assistant: Assistant, restored?: {pending?: Pending; selected?: string}, includeList = true) {
  const {view, refresh, current, bindingSignal, recheckHistory} = usePrimary();
  const node = availablePrimary(view.device);
  const [list, setList] = useState<ConversationList>();
  const [detail, setDetail] = useState<ConversationPage>();
  const [selected, setSelected] = useState(restored?.selected);
  const [pending, setPending] = useState(restored?.pending);
  const pendingRef = useRef(restored?.pending);
  const [error, setError] = useState('');
  const [relayDown, setRelayDown] = useState(false);
  const [receipt, setReceipt] = useState('');
  const [busy, setBusy] = useState(false);
  const active = useRef<AbortController | null>(null);
  const selectedRef = useRef(restored?.selected);
  const listCursors = useRef(new Set<string>());
  const messageCursors = useRef(new Set<string>());
  const sameBinding = useCallback((target: string) => {
    const device = current.current.device;
    return !current.current.change && device?.node_id === target && device.status === 'available' && device.guarded;
  }, [current]);

  const remember = useCallback((value?: Pending) => {
    pendingRef.current = value;
    setPending(value);
  }, []);

  const select = useCallback((id?: string) => {
    selectedRef.current = id;
    setSelected(id);
  }, []);

  const run = useCallback(async (target: string, fn: (signal: AbortSignal) => Promise<void>, access?: AbortSignal) => {
    if (active.current || !sameBinding(target)) return;
    const controller = new AbortController();
    const binding = bindingSignal.current.signal;
    const signal = AbortSignal.any(access ? [controller.signal, binding, access] : [controller.signal, binding]);
    active.current = controller;
    setError('');
    setBusy(true);
    try {
      await fn(signal);
    } catch (problem) {
      if (signal.aborted) return;
      if (historyUnavailable(problem)) {
        setRelayDown(true);
        setList(undefined);
        setDetail(undefined);
        recheckHistory();
      }
      setError('暂时无法读取主电脑历史。');
    } finally {
      if (active.current === controller) {
        active.current = null;
        setBusy(false);
      }
    }
  }, [bindingSignal, recheckHistory, sameBinding]);

  const listPage = useCallback(async (target: string, signal: AbortSignal, cursor?: string): Promise<void> => {
    let page: ConversationList;
    try {
      page = await chatApi.list(assistant, target, signal, cursor);
    } catch (error) {
      if (!cursor || code(error) !== 'invalid_cursor') throw error;
      return listPage(target, signal);
    }
    if (signal.aborted || !sameBinding(target)) return;
    if (!cursor) listCursors.current.clear();
    if (page.next_cursor && listCursors.current.has(page.next_cursor)) throw new Error('重复的历史游标');
    if (page.next_cursor) listCursors.current.add(page.next_cursor);
    setList(old => cursor
      ? {...page, items: [...(old?.items ?? []), ...page.items.filter(item => !old?.items.some(previous => previous.id === item.id))]}
      : page);
    setRelayDown(false);
  }, [assistant, sameBinding]);

  const detailPage = useCallback(async (target: string, id: string, signal: AbortSignal, previous?: ConversationPage): Promise<void> => {
    const cursor = previous?.next_cursor ?? undefined;
    let page: ConversationPage;
    try {
      page = await chatApi.get(assistant, id, target, signal, cursor);
    } catch (error) {
      if (cursor && code(error) === 'invalid_cursor') return detailPage(target, id, signal);
      if (code(error) === 'not_found' && !signal.aborted) {
        setDetail(undefined);
        select();
        setError('主电脑上已找不到此会话。');
        return;
      }
      throw error;
    }
    if (signal.aborted || !sameBinding(target) || selectedRef.current !== id) return;
    if (previous && page.version !== previous.version) return detailPage(target, id, signal);
    if (!cursor) messageCursors.current.clear();
    if (page.next_cursor && messageCursors.current.has(page.next_cursor)) throw new Error('重复的消息游标');
    if (page.next_cursor) messageCursors.current.add(page.next_cursor);
    setDetail(previous ? {...page, messages: [...previous.messages, ...page.messages]} : page);
    setRelayDown(false);
  }, [assistant, sameBinding, select]);

  const read = useCallback((target: string) => run(target, async signal => {
    if (includeList) await listPage(target, signal);
    if (selectedRef.current && !signal.aborted) await detailPage(target, selectedRef.current, signal);
  }), [detailPage, includeList, listPage, run]);

  useEffect(() => {
    if (node && (includeList || selectedRef.current)) void read(node);
    else {
      setList(undefined);
      setDetail(undefined);
    }
    return () => {
      active.current?.abort();
      active.current = null;
      setBusy(false);
    };
  }, [node, includeList, read]);

  function open(id: string, expected?: {node: string; access: AbortSignal}) {
    if (!node || !sameBinding(node) || pendingRef.current || active.current ||
        (expected && (expected.node !== node || expected.access.aborted))) return false;
    select(id);
    setDetail(undefined);
    setReceipt('');
    void run(node, signal => detailPage(node, id, signal), expected?.access);
    return true;
  }

  const reload = async () => {
    const verified = await refresh();
    if (verified?.node_id && verified.status === 'available' && verified.guarded) await read(verified.node_id);
  };

  async function submit(next: Pending, complete: (target: ConversationTarget | null) => void, onUnwritable?: (info: UnwritableSaveInfo) => void) {
    if (!node || next.node !== node || !sameBinding(node) || active.current) return;
    const previous = pendingRef.current;
    if (previous && previous !== next) return;
    remember(next);
    return run(node, async signal => {
      const verified = await refresh();
      if (signal.aborted) return;
      if (!verified || !sameBinding(node)) {
        setError('请等原主电脑恢复后手动继续写入。');
        return;
      }
      let work = next;
      let target = work.kind === 'save' ? work.target : null;
      let receipt: Conversation | null = null;
      setReceipt('');
      try {
        for (;;) {
          const request = work.request ?? (!target ?
            {kind: 'create', operation_id: id(), title: autoChatTitle(work.kind === 'save' ? work.turns[0].content : '')} as const :
            work.kind === 'save' && work.saved < work.turns.length ?
              {kind: 'append', id: target.id, operation_id: id(), expected_version: target.version, messages: work.turns.slice(work.saved, work.saved + 2)} as const :
              undefined);
          if (!request) break;
          if (!sameBinding(node) || signal.aborted) return;
          work = {...work, request};
          remember(work);
          const result = await chatApi.write(assistant, node, request, signal);
          if (signal.aborted || !sameBinding(node)) return;
          receipt = result;
          target = result && {id: result.id, version: result.version};
          if (work.kind === 'edit') break;
          work = {...work, target, saved: work.saved + (request.kind === 'append' ? request.messages.length : 0), request: undefined};
          remember(work);
        }
      } catch (problem) {
        if (signal.aborted) return;
        const failure = code(problem);
        if (historyUnavailable(problem)) {
          setRelayDown(true);
          setList(undefined);
          setDetail(undefined);
          recheckHistory();
        }
        const unsavedCount = work.kind === 'save' ? work.turns.length - work.saved : 0;
        const rangeHint = work.kind === 'save' && unsavedCount > 0
          ? `（已落盘 ${work.saved} 条，未保存 ${unsavedCount} 条，均保留在本页）`
          : '';
        if (work.kind === 'save' && (failure === 'invalid_chat_request' || failure === 'chat_payload_too_large')) {
          remember();
          if (receipt) {
            select(receipt.id);
            setList(old => ({...(old ?? newList()), items: [receipt!, ...(old?.items.filter(item => item.id !== receipt!.id) ?? [])]}));
            try {await detailPage(node, receipt.id, signal);} catch { /* keep partial state */ }
          }
          onUnwritable?.({target, saved: work.saved, unsaved: work.turns.slice(work.saved), code: failure});
          setError(`主电脑拒绝保存超限或旧节点不支持的消息${rangeHint}。未保存内容保留在本页，后续较短轮次仍可继续保存。`);
          return;
        }
        if (failure === 'version_conflict' || failure === 'operation_conflict') {
          remember(work.kind === 'save' ? {...work, request: undefined} : undefined);
          const conflictId = work.kind === 'save' ? work.target?.id : selectedRef.current;
          if (conflictId) {
            select(conflictId);
            setDetail(undefined);
            try {await detailPage(node, conflictId, signal);} catch { /* preserve the uncommitted content */ }
          }
          setError(failure === 'version_conflict' ? `会话版本已变化${rangeHint}。核对最新版本后可手动继续。`
            : `操作编号发生冲突${rangeHint}。手动继续时会使用新编号。`);
        } else if (failure === 'not_found') {
          if (work.kind === 'edit') remember();
          setError(`主电脑上已找不到目标会话${rangeHint}。`);
        } else if (failure === 'chat_device_failure') {
          setError(`主电脑报告存储失败${rangeHint}。请检查客户端。`);
        } else {
          setError(`落盘回执未确认${rangeHint}。恢复后可手动核对或用同一操作编号继续。`);
        }
        return;
      }
      if (signal.aborted || !sameBinding(node)) return;
      remember();
      complete(target);
      setRelayDown(false);
      if (receipt) {
        const summary = receipt;
        select(summary.id);
        setDetail(undefined);
        setList(old => ({...(old ?? newList()), items: [summary, ...(old?.items.filter(item => item.id !== summary.id) ?? [])]}));
        setReceipt('主电脑已保存');
      } else if (work.kind === 'edit' && work.request.kind === 'delete') {
        const deleted = work.request.id;
        if (selectedRef.current === deleted) {select(); setDetail(undefined);}
        setList(old => old && {...old, items: old.items.filter(item => item.id !== deleted)});
        setReceipt('主电脑已删除会话');
      }
      if (receipt) await detailPage(node, receipt.id, signal);
      else if (target && work.kind === 'save') {
        select(target.id);
        await detailPage(node, target.id, signal);
        setReceipt('主电脑已保存');
      }
      if (includeList) await listPage(node, signal);
    });
  }

  function retry(complete: (target: ConversationTarget | null) => void, onUnwritable?: (info: UnwritableSaveInfo) => void) {
    const work = pendingRef.current;
    if (!work) return;
    if (work.kind === 'save' && !work.request && work.target) {
      if (!detail || detail.id !== work.target.id) return;
      const updated = {...work, target: {id: detail.id, version: detail.version}};
      remember(updated);
      return submit(updated, complete, onUnwritable);
    }
    return submit(work, complete, onUnwritable);
  }

  return {
    node, list: node && !relayDown ? list : undefined, detail: node && !relayDown ? detail : undefined,
    selected, pending, busy, error, relayDown, receipt, open, reload, retry, clearReceipt: () => setReceipt(''),
    canRetry: !!pending && pending.node === node &&
      (pending.kind === 'edit' || !!pending.request || !pending.target || detail?.id === pending.target.id),
    loadMore: () => node && list?.next_cursor && run(node, signal => listPage(node, signal, list.next_cursor ?? undefined)),
    loadMessages: () => node && detail?.next_cursor && run(node, signal => detailPage(node, detail.id, signal, detail)),
    reset: () => {
      remember();
      select();
      setDetail(undefined);
      setError('');
      setReceipt('');
    },
    save: (target: ConversationTarget | null, turns: ModelInferenceTurn[], complete: (savedTarget: ConversationTarget | null) => void, onUnwritable?: (info: UnwritableSaveInfo) => void) =>
      node && submit({kind: 'save', node, target, turns, saved: 0}, complete, onUnwritable),
    edit: (operation: ChatWrite, complete: () => void) => node && submit({kind: 'edit', node, request: operation}, () => complete()),
  };
}
