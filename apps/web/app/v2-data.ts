'use client';

import {useEffect, useState} from 'react';
import {api, ApiError, STATUS_TEXT, type App, type Inputs, type Run} from './api-client';

export type RunDetail = Run & {config?: Inputs};
export type RunSummary = Pick<Run, 'id' | 'app_id' | 'status' | 'budget_points' | 'spent_points' | 'updated_at'>;
export type RunPage = {items: RunSummary[]; next_cursor?: string | null};

export function runListPath(cursor?: string) {
  return `/runs?limit=20${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`;
}

export function useResource<T>(path: string | null, revision: number | string = 0) {
  const [retry, setRetry] = useState(0);
  const [response, setResponse] = useState<{path: string; data?: T; error?: boolean}>();
  useEffect(() => {
    if (!path) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    api<T>(path, {signal})
      .then(data => {if (!controller.signal.aborted) setResponse({path, data});})
      .catch(() => {if (!controller.signal.aborted) setResponse({path, error: true});});
    return () => controller.abort();
  }, [path, revision, retry]);
  const current = response?.path === path ? response : undefined;
  return {data: current?.data, error: current?.error, pending: !!path && !current,
    reload: () => {setResponse(undefined); setRetry(value => value + 1);}};
}

export function useCatalog() {
  return useResource<{items: App[]}>('/apps');
}

type RecentRun = {kind: 'run'; id: string; title?: string; app_id: string; status: string; updated_at: string};
type RecentSession = {kind: 'device_session'; id: string; title: string; app_id: 'livetalking'; status: string; created_at: string; updated_at: string;
  started_at?: string; stopped_at?: string; released_at?: string; release: 'not_claimed' | 'pending' | 'confirmed' | 'unconfirmed'};
export type RecentItem = RecentRun | RecentSession;
export type RecentPage = {items: RecentItem[]; next_cursor?: string | null; source: 'recent' | 'runs'};

export async function loadRecent(signal: AbortSignal, cursor?: string, source: RecentPage['source'] = 'recent'): Promise<RecentPage> {
  if (source === 'recent') {
    try {
      const path = runListPath(cursor).replace('/runs', '/recent');
      const page = await api<Omit<RecentPage, 'source'>>(path, {signal});
      if (!Array.isArray(page.items) || page.items.some(item => !item || (item.kind !== 'run' && item.kind !== 'device_session'))) {
        throw new Error('无效的活动摘要');
      }
      return {...page, source};
    } catch (error) {
      if (cursor || signal.aborted || error instanceof ApiError && ![404, 405, 501, 503].includes(error.status)) throw error;
    }
  }
  const page = await api<RunPage>(runListPath(cursor), {signal});
  return {...page, source: 'runs', items: page.items.map(run => ({...run, kind: 'run'}))};
}

export function activeTask(item: RecentItem) {
  return item.kind === 'run' ? ['PENDING', 'PREPARING', 'RUNNING', 'STOPPING', 'RECONCILING'].includes(item.status)
    : ['PENDING', 'STARTING', 'READY'].includes(item.status) || item.release === 'pending';
}

export function useRecentActivity(actor: string | undefined, revision: number) {
  const [retry, setRetry] = useState(0);
  const [result, setResult] = useState<{data?: RecentPage; error?: boolean}>();
  useEffect(() => {
    if (!actor) return;
    const controller = new AbortController();
    let loading = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = async () => {
      clearTimeout(timer);
      if (document.hidden || loading || controller.signal.aborted) return;
      loading = true;
      try {
        const data = await loadRecent(AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]));
        if (controller.signal.aborted) return;
        setResult({data});
        if (data.items.some(activeTask)) timer = setTimeout(refresh, 10000);
      } catch {
        if (!controller.signal.aborted) setResult({error: true});
      } finally {
        loading = false;
      }
    };
    void refresh();
    document.addEventListener('visibilitychange', refresh);
    return () => {
      clearTimeout(timer);
      controller.abort();
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [actor, revision, retry]);
  return {...result, pending: !!actor && !result, reload: () => {setResult(undefined); setRetry(value => value + 1);}};
}

export function recentStatus(item: RecentItem) {
  if (item.kind === 'run') return (STATUS_TEXT as Record<string, string>)[item.status] ?? item.status;
  return ({PENDING: '等待领取', STARTING: '启动中', READY: '运行中', STOPPED: '已停止', FAILED: '启动或运行失败', INTERRUPTED: '已中断'} as Record<string,string>)[item.status] ?? '状态待核对';
}

export function releaseStatus(item: RecentSession) {
  if (item.release === 'confirmed' && item.released_at) return '已收到设备释放回执';
  if (item.release === 'not_claimed') return '未记录到设备领取';
  if (item.release === 'pending') return '等待设备释放确认';
  return '资源释放未确认';
}
