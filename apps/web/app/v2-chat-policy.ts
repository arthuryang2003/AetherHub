import type {ModelEntry, ModelInferenceTurn, ModelPricing, ModelProviderKind, ModelQuota, ModelService, ModelServiceListing, PlatformCatalogListing} from './model-service-policy';
import type {PairedNode} from './node-client';

export const assistants = [
  {id: 'gpt', label: 'GPT'},
  {id: 'gemini', label: 'Gemini'},
  {id: 'claude', label: 'Claude'},
  {id: 'general', label: '通用助手'},
] as const;
export type Assistant = typeof assistants[number]['id'];
export const isAssistant = (value: unknown): value is Assistant => assistants.some(item => item.id === value);

export const primaryLabels = {
  unbound: '尚未指定主电脑',
  available: '主电脑在线 · 聊天存储可用',
  offline: '主电脑离线',
  paused: '主电脑已暂停',
  disabled: '客户端尚未启用聊天存储',
  revoked: '主电脑已撤销授权',
  expired: '主电脑授权已过期',
} as const;
export type PrimaryStatus = keyof typeof primaryLabels;
export type PrimaryDevice = {node_id: string | null; status: PrimaryStatus; guarded: boolean};
export const availablePrimary = (device?: PrimaryDevice) =>
  device?.status === 'available' && device.guarded ? device.node_id : null;

export type Conversation = {id: string; assistant: Assistant; title: string; version: number; created_at: string; updated_at: string};
export type Message = ModelInferenceTurn & {id: string; created_at: string};
export type ConversationList = {items: Conversation[]; next_cursor: string | null};
export type ConversationPage = Conversation & {messages: Message[]; next_cursor: string | null};

export type ChatWrite =
  | {kind: 'create'; operation_id: string; title?: string}
  | {kind: 'append'; id: string; operation_id: string; expected_version: number; messages: ModelInferenceTurn[]}
  | {kind: 'rename'; id: string; operation_id: string; expected_version: number; title: string}
  | {kind: 'delete'; id: string; operation_id: string; expected_version: number};

const encoder = new TextEncoder();
export const chatBytes = (value: string) => encoder.encode(value).length;
const opaque = (v: unknown): v is string => typeof v === 'string' && /^[a-zA-Z0-9_-]{1,128}$/.test(v);
const date = (v: unknown): v is string => typeof v === 'string' && Number.isFinite(Date.parse(v));
const cursor = (v: unknown): v is string | null => v === null || typeof v === 'string' && /^[a-zA-Z0-9_-]{1,512}$/.test(v);
const record = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
const textWithin = (v: unknown, max: number): v is string => typeof v === 'string' && !!v.trim() && !v.includes('\0') && chatBytes(v) <= max;
export const CHAT_MESSAGE_MAX_BYTES = 24 * 1024;
export const CHAT_TOTAL_MAX_BYTES = 60 * 1024;
export const CHAT_HISTORY_MESSAGE_MAX_BYTES = 24 * 1024;
export const validTitle = (v: unknown): v is string => textWithin(v, 240);
export const validChatMessage = (v: unknown): v is string => textWithin(v, CHAT_HISTORY_MESSAGE_MAX_BYTES);

export function readPrimary(value: unknown, guarded: boolean): PrimaryDevice {
  if (!record(value) || typeof value.status !== 'string' || !Object.hasOwn(primaryLabels, value.status) ||
      !(value.status === 'unbound' ? value.node_id === null : opaque(value.node_id))) throw new Error('无效的主电脑状态');
  return {node_id: value.node_id as string | null, status: value.status as PrimaryStatus, guarded};
}

export function eligiblePrimary(node: PairedNode) {
  return node.platform === 'windows' && node.arch === 'amd64' && node.status.toLowerCase() === 'online' &&
    node.capabilities?.includes('chat-history-v1') === true;
}

export function readConversation(value: unknown, assistant: Assistant): Conversation {
  if (!record(value) || value.assistant !== assistant || !opaque(value.id) || !validTitle(value.title) ||
      typeof value.version !== 'number' || !Number.isSafeInteger(value.version) || value.version < 1 ||
      !date(value.created_at) || !date(value.updated_at)) throw new Error('无效的会话回执');
  return {id: value.id, assistant, title: value.title, version: value.version, created_at: value.created_at, updated_at: value.updated_at};
}

export function readConversationList(value: unknown, assistant: Assistant): ConversationList {
  if (!record(value) || !Array.isArray(value.items) || value.items.length > 20 || !cursor(value.next_cursor)) throw new Error('无效的会话列表');
  return {items: value.items.map(item => readConversation(item, assistant)), next_cursor: value.next_cursor};
}

export function readConversationPage(value: unknown, assistant: Assistant, id: string): ConversationPage {
  const view = readConversation(value, assistant);
  if (!record(value) || view.id !== id || !Array.isArray(value.messages) ||
      value.messages.length > 20 || !cursor(value.next_cursor)) throw new Error('无效的会话详情');
  const messages = value.messages.map((item): Message => {
    if (!record(item) || !opaque(item.id) || !date(item.created_at) ||
        (item.role !== 'user' && item.role !== 'assistant') || !validChatMessage(item.content)) throw new Error('无效的历史消息');
    return {id: item.id, role: item.role, content: item.content, created_at: item.created_at};
  });
  return {...view, messages, next_cursor: value.next_cursor};
}

export function autoChatTitle(firstPrompt: string): string | undefined {
  const compact = firstPrompt.replace(/[\s\0]+/gu, ' ').trim();
  const characters = Array.from(compact);
  return (characters.length > 42 ? characters.slice(0, 41).join('') + '…' : compact) || undefined;
}

export function contextFor(history: readonly ModelInferenceTurn[], prompt: string) {
  if (!textWithin(prompt, CHAT_MESSAGE_MAX_BYTES)) return null;
  const messages: ModelInferenceTurn[] = [{role: 'user', content: prompt}];
  let bytes = chatBytes(prompt);
  for (let i = history.length - 2; i >= 0 && messages.length < 9; i -= 2) {
    const user = history[i];
    const assistant = history[i + 1];
    if (user.role !== 'user' || assistant.role !== 'assistant' ||
        !textWithin(user.content, CHAT_MESSAGE_MAX_BYTES) ||
        !textWithin(assistant.content, CHAT_MESSAGE_MAX_BYTES)) break;
    const nextBytes = bytes + chatBytes(user.content) + chatBytes(assistant.content);
    if (nextBytes > CHAT_TOTAL_MAX_BYTES) break;
    messages.unshift({role: 'user', content: user.content}, {role: 'assistant', content: assistant.content});
    bytes = nextBytes;
  }
  return {messages, bytes, omitted: history.length + 1 - messages.length};
}

export function modelFamily(modelId: string, providerKind?: ModelProviderKind): Assistant {
  const matched = /(?:^|[/_-])(gpt|gemini|claude)(?:[-_.0-9]|$)/i.exec(modelId)?.[1].toLowerCase();
  if (matched === 'gpt' || matched === 'gemini' || matched === 'claude') return matched;
  if (providerKind === 'openai') return 'gpt';
  if (providerKind === 'gemini') return 'gemini';
  return 'general';
}

const chatPresetBases: Partial<Record<ModelProviderKind, string>> = {
  openai: 'https://api.openai.com/v1',
  gemini: 'https://generativelanguage.googleapis.com/v1beta',
  hops: 'https://hopsapi.com/v1',
};

export function assistantModels(list: ModelServiceListing, assistant: Assistant) {
  if (!list.available || !list.inference_available) return [];
  return list.items.flatMap(service => {
    const preset = chatPresetBases[service.provider_kind];
    if (service.scope !== 'personal' || !preset ||
        service.base_url !== preset || !service.credential_configured || !service.enabled) return [];
    return service.models.filter(model => model.enabled && modelFamily(model.model, service.provider_kind) === assistant)
      .map(model => ({service, model, key: `personal:${service.id}:${model.id}:${service.revision}`}));
  });
}

export function platformModelAssistant(providerKind: ModelProviderKind): Assistant {
  if (providerKind === 'openai') return 'gpt';
  if (providerKind === 'gemini') return 'gemini';
  // Platform Hops / compatible catalog items only expose provider_kind + display name.
  // Never guess aliases to force them into gpt/gemini/claude; route them to the general compatible entry.
  return 'general';
}

export function assistantForChoice(choice: ChatModelChoice): Assistant {
  return choice.scope === 'platform'
    ? platformModelAssistant(choice.providerKind)
    : modelFamily(choice.upstreamModel, choice.providerKind);
}

export type ChatModelChoice =
  | {
    key: string;
    scope: 'personal';
    serviceId: string;
    modelId: string;
    revision: number;
    providerKind: ModelProviderKind;
    serviceName: string;
    modelName: string;
    upstreamModel: string;
    service: ModelService;
    model: ModelEntry;
  }
  | {
    key: string;
    scope: 'platform';
    serviceId: string;
    modelId: string;
    revision: number;
    providerKind: ModelProviderKind;
    name: string;
    pricing: ModelPricing;
    quota?: ModelQuota;
  };

export function chatModelChoices(
  personal: ModelServiceListing | undefined,
  platform: PlatformCatalogListing | undefined,
  assistant: Assistant,
): {personal: Extract<ChatModelChoice, {scope: 'personal'}>[]; platform: Extract<ChatModelChoice, {scope: 'platform'}>[]} {
  const personalItems = personal ? assistantModels(personal, assistant).map(({service, model, key}) => ({
    key,
    scope: 'personal' as const,
    serviceId: service.id,
    modelId: model.id,
    revision: service.revision,
    providerKind: service.provider_kind,
    serviceName: service.name,
    modelName: model.name,
    upstreamModel: model.model,
    service,
    model,
  })) : [];

  const platformItems = platform?.available ? platform.items.filter(item =>
    platformModelAssistant(item.provider_kind) === assistant,
  ).map(item => ({
    key: `platform:${item.service_id}:${item.model_id}:${item.revision}:${item.pricing.price_version}`,
    scope: 'platform' as const,
    serviceId: item.service_id,
    modelId: item.model_id,
    revision: item.revision,
    providerKind: item.provider_kind,
    name: item.name,
    pricing: item.pricing,
    quota: item.quota,
  })) : [];

  return {personal: personalItems, platform: platformItems};
}

export function allChatModelChoices(
  personal: ModelServiceListing | undefined,
  platform: PlatformCatalogListing | undefined,
): {personal: Extract<ChatModelChoice, {scope: 'personal'}>[]; platform: Extract<ChatModelChoice, {scope: 'platform'}>[]} {
  const personalItems = personal && personal.available && personal.inference_available ? personal.items.flatMap(service => {
    const preset = chatPresetBases[service.provider_kind];
    if (service.scope !== 'personal' || !preset ||
        service.base_url !== preset || !service.credential_configured || !service.enabled) return [];
    return service.models.filter(model => model.enabled).map(model => ({
      key: `personal:${service.id}:${model.id}:${service.revision}`,
      scope: 'personal' as const,
      serviceId: service.id,
      modelId: model.id,
      revision: service.revision,
      providerKind: service.provider_kind,
      serviceName: service.name,
      modelName: model.name,
      upstreamModel: model.model,
      service,
      model,
    }));
  }) : [];

  const platformItems = platform?.available ? platform.items.map(item => ({
    key: `platform:${item.service_id}:${item.model_id}:${item.revision}:${item.pricing.price_version}`,
    scope: 'platform' as const,
    serviceId: item.service_id,
    modelId: item.model_id,
    revision: item.revision,
    providerKind: item.provider_kind,
    name: item.name,
    pricing: item.pricing,
    quota: item.quota,
  })) : [];

  return {personal: personalItems, platform: platformItems};
}

export function authorizationBindingKey(params: {
  actor: string;
  conversationId: string;
  choice: ChatModelChoice;
  maxChargeMinor: number;
}) {
  const priceVersion = params.choice.scope === 'platform' ? params.choice.pricing.price_version : 0;
  return [
    params.actor,
    params.conversationId,
    params.choice.scope,
    params.choice.serviceId,
    params.choice.modelId,
    params.choice.revision,
    priceVersion,
    params.maxChargeMinor,
  ].join('|');
}
