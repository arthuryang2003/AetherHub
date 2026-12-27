import {ApiError, api, apiResponse, body, esc} from './api-client';
import {readConversation, readConversationList, readConversationPage, readPrimary, type Assistant, type ChatWrite} from './v2-chat-policy';

const primaryPath = '/chat/primary-device';
const guardHeader = 'X-Chat-Primary-Device';
const timed = (signal?: AbortSignal, ms = 28000) =>
  signal ? AbortSignal.any([signal, AbortSignal.timeout(ms)]) : AbortSignal.timeout(ms);

function historyPath(assistant: Assistant, id?: string, next?: string, limit = 20) {
  const query = new URLSearchParams({assistant});
  if (next) query.set('cursor', next);
  query.set('limit', String(limit));
  return `/chat/conversations${id ? '/' + esc(id) : ''}?${query}`;
}

const historyOptions = (node: string, signal: AbortSignal) => ({
  headers: {[guardHeader]: node},
  signal: timed(signal),
});

async function primary(response: Response) {
  return readPrimary(await response.json(), response.headers.get(guardHeader) === 'required');
}

export function historyUnavailable(error: unknown) {
  return (error instanceof DOMException && error.name === 'TimeoutError') ||
    (error instanceof ApiError && (error.status === 0 || [
      'chat_primary_changed', 'chat_primary_required', 'chat_device_unavailable', 'chat_device_timeout',
      'chat_relay_unavailable', 'nodes_unavailable',
    ].includes(error.code ?? '')));
}

export const chatApi = {
  primary: async (signal?: AbortSignal) => {
    const options = {signal: timed(signal, 10000)};
    const response = await apiResponse(primaryPath, options);
    if (!response.ok) {
      // Primary-state errors only need their status for Web availability.
      throw new Error(`主电脑状态不可用 (${response.status})`);
    }
    return primary(response);
  },
  select: async (node_id: string, signal: AbortSignal) => {
    await api(primaryPath, {...body({node_id}, 'PUT'), signal: timed(signal, 10000)});
  },
  unbind: (signal: AbortSignal) => api<void>(primaryPath, {method: 'DELETE', signal: timed(signal, 10000)}),
  list: async (assistant: Assistant, node: string, signal: AbortSignal, cursor?: string) =>
    readConversationList(await api(historyPath(assistant, undefined, cursor), historyOptions(node, signal)), assistant),
  recent: async (assistant: Assistant, node: string, signal: AbortSignal) =>
    readConversationList(await api(historyPath(assistant, undefined, undefined, 5), historyOptions(node, signal)), assistant),
  get: async (assistant: Assistant, id: string, node: string, signal: AbortSignal, cursor?: string) =>
    readConversationPage(await api(historyPath(assistant, id, cursor), historyOptions(node, signal)), assistant, id),
  write: async (assistant: Assistant, node: string, operation: ChatWrite, signal: AbortSignal) => {
    const query = `?assistant=${assistant}`;
    const base = '/chat/conversations';
    const options = historyOptions(node, signal);
    if (operation.kind === 'create') {
      const {operation_id, title} = operation;
      const view = readConversation(await api(base + query, {...body({operation_id, title}), ...options}), assistant);
      if (view.version !== 1) throw new Error('无效的新会话回执');
      return view;
    }
    const {id, operation_id, expected_version} = operation;
    const item = base + '/' + esc(id);
    if (operation.kind === 'delete') {
      const response = await api<void>(item + query, {...body({operation_id, expected_version}, 'DELETE'), ...options});
      if (response !== undefined) throw new Error('无效的删除回执');
      return null;
    }
    const append = operation.kind === 'append';
    const payload = append ? {messages: operation.messages} : {title: operation.title};
    const path = `${item}${append ? '/messages' : ''}${query}`;
    const view = readConversation(await api(path, {...body({operation_id, expected_version, ...payload}, append ? 'POST' : 'PATCH'), ...options}), assistant);
    if (view.id !== id || view.version !== expected_version + 1) throw new Error('无效的写入回执');
    return view;
  },
};
