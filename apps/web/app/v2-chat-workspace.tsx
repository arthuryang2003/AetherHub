'use client';

import {ArrowLeft, Asterisk, Bot, Check, ChevronDown, Copy, History, MessageSquare, Plus, RefreshCw, Send, Sparkles, X} from 'lucide-react';
import Link from 'next/link';
import {flushSync} from 'react-dom';
import {useEffect, useLayoutEffect, useRef, useState, type FormEvent} from 'react';
import {ApiError, cookieSession, minorPoints} from './api-client';
import {useChatArchive, type ConversationTarget, type UnwritableSaveInfo} from './chat-archive';
import {ChatContent} from './chat-content';
import {chatEnterSends} from './chat-policy';
import {
  billingStatusLabels, classifyInferenceError, mergeDisplayTurns, PlatformBudgetBar, unsavedRangeSummary,
  type CachedAuthorization, type ChatAttempt, type ChatDraft, type LocalTurn, type UnwritableTurnGroup,
} from './chat-session-shared';
import {assistants, authorizationBindingKey, CHAT_MESSAGE_MAX_BYTES, chatBytes, chatModelChoices, contextFor, validChatMessage, validTitle, type Assistant, type ChatModelChoice} from './v2-chat-policy';
import {primarySummary, usePrimary} from './chat-primary';
import {useRecentChatNavigation} from './recent-chat';
import {useConsole} from './v2-console';
import {useV2Session} from './v2-session';
import {createModelInferenceId, modelServiceApi, type ModelInferenceTurn, type ModelServiceListing, type PlatformCatalogListing} from './model-service-client';
import {formatMinorRate, minimumPlatformChargeMinor, recommendedPlatformChargeMinor} from './model-service-policy';
import './v2-chat-workspace.css';

export type {ChatDraft};

const icons = {gpt: Bot, gemini: Sparkles, claude: Asterisk, general: MessageSquare};
const searchModels = '/dashboard/models';
const assistantName = (id: Assistant) => assistants.find(item => item.id === id)?.label ?? 'AI 助手';
const makeTempConversationId = () => `tmp_${crypto.randomUUID().replace(/-/g, '')}`;

export function AssistantCenter() {
  const {view, deviceName} = usePrimary();
  const available = view.device?.status === 'available' && view.device.guarded;
  return <section className="av-page">
    <h1>GPT &amp; Gemini</h1>
    <div className="av-chat-primary-compact">
      <span className={available ? 'av-chat-online' : ''}><span className={`av-status-dot${available ? ' av-online' : ''}`} aria-hidden="true"/> {deviceName ? `${deviceName} · ` : ''}{primarySummary(view)}</span>
      <Link className="av-button" href="/dashboard/devices">设备中心</Link>
    </div>
    <div className="av-assistant-grid">
      {assistants.map(({id, label}) => {
        const Icon = icons[id];
        return <Link className="av-card av-assistant-card" key={id} href={`/dashboard/chat/${id}`}>
          <Icon size={24} aria-hidden="true"/><h2>{label}</h2>
        </Link>;
      })}
    </div>
    <p className="av-muted av-assistant-help">支持个人 API Key（OpenAI、Google Gemini、HopsAPI，0 积分）与平台供给模型（按 Token 计费）。平台 Hops 兼容模型统一归入「通用助手」，不按别名误归入其他模型。可在 <Link href={searchModels}>模型服务</Link> 管理个人模型。</p>
  </section>;
}

export function ChatWorkspace({assistant}: {assistant: Assistant}) {
  const {view} = usePrimary();
  const [suspended, setSuspended] = useState(false);
  useEffect(() => {
    const hide = (event: PageTransitionEvent) => {
      if (event.persisted) flushSync(() => setSuspended(true));
    };
    const show = (event: PageTransitionEvent) => {
      // The shared session watcher verifies the cookie when the page is restored.
      if (event.persisted) setSuspended(false);
    };
    window.addEventListener('pagehide', hide);
    window.addEventListener('pageshow', show);
    return () => {
      window.removeEventListener('pagehide', hide);
      window.removeEventListener('pageshow', show);
    };
  }, []);
  if (suspended) return <section className="av-page"><h1>{assistantName(assistant)}</h1><p role="status">正在重新核对登录和主电脑…</p></section>;
  return <ChatPage key={`${assistant}:${view.generation}`} assistant={assistant} draftKey={`${assistant}:${view.lastBinding ?? ''}`}/>;
}

function ChatPage({assistant, draftKey}: {assistant: Assistant; draftKey: string}) {
  const {actor} = useV2Session();
  const primary = usePrimary();
  const {consumeChatPrompt} = useConsole();
  const {intent, consume, drafts, guard} = useRecentChatNavigation();
  const [restored] = useState(() => drafts.get(draftKey));
  const archive = useChatArchive(assistant, restored);
  const previousDraftKey = useRef(draftKey);
  const [listing, setListing] = useState<ModelServiceListing>();
  const [platformCatalog, setPlatformCatalog] = useState<PlatformCatalogListing>();
  const [modelsError, setModelsError] = useState(false);
  const [revision, setRevision] = useState(0);
  const [modelKey, choose] = useState(() => restored?.modelKey ?? '');
  const [prompt, setPrompt] = useState(() => restored?.prompt ?? consumeChatPrompt(assistant) ?? '');
  const [consent, setConsent] = useState(false);
  const [authorization, setAuthorization] = useState<CachedAuthorization | null>(() => restored?.authorization ?? null);
  const [budgetByModel, setBudgetByModel] = useState<Record<string, number>>(() =>
    restored?.modelKey && restored?.budgetMinor ? {[restored.modelKey]: restored.budgetMinor} : {},
  );
  const [tempConvId, setTempConvId] = useState(() => restored?.tempConvId ?? restored?.selected ?? makeTempConversationId());
  const [temporary, setTemporary] = useState(restored?.temporary ?? false);
  const [confirmTemp, setConfirmTemp] = useState(false);
  const [confirmSave, setConfirmSave] = useState<string | null>(null);
  const [local, setLocal] = useState<LocalTurn | undefined>(restored?.local);
  const [unwritable, setUnwritable] = useState<UnwritableTurnGroup[]>(() => restored?.unwritable ?? []);
  const [attempt, setAttempt] = useState<ChatAttempt | undefined>(restored?.attempt);
  const [modelNotice, setModelNotice] = useState('');
  const [sending, setSending] = useState(false);
  const [composing, setComposing] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [primaryExpanded, setPrimaryExpanded] = useState(false);
  const [edit, setEdit] = useState<'rename' | 'delete' | 'new'>();
  const [title, setTitle] = useState('');
  const modelRequest = useRef<AbortController | null>(null);
  const selectedKeyRef = useRef(modelKey);
  const composer = useRef<HTMLTextAreaElement>(null);
  const transcript = useRef<HTMLDivElement>(null);
  const dialogue = useRef<HTMLDivElement>(null);

  useEffect(() => {
    selectedKeyRef.current = modelKey;
  }, [modelKey]);

  useEffect(() => {
    const staged = consumeChatPrompt(assistant);
    if (staged) {
      setPrompt(current => current || staged);
      composer.current?.focus();
    }
  }, [assistant, consumeChatPrompt]);

  useEffect(() => {
    const op = new AbortController();
    setModelsError(false);
    void Promise.allSettled([
      modelServiceApi.list('personal', op.signal),
      modelServiceApi.platformCatalog(op.signal),
    ]).then(([personalResult, platformResult]) => {
      if (op.signal.aborted) return;
      let anyOk = false;
      const nextPersonal: ModelServiceListing = personalResult.status === 'fulfilled'
        ? (anyOk = true, personalResult.value)
        : {available: false, transport_available: false, inference_available: false, platform_manage_available: false, items: []};
      const nextPlatform: PlatformCatalogListing = platformResult.status === 'fulfilled'
        ? (anyOk = true, platformResult.value)
        : {available: false, items: []};
      setListing(nextPersonal);
      setPlatformCatalog(nextPlatform);
      if (!anyOk) setModelsError(true);
      const nextGrouped = chatModelChoices(nextPersonal, nextPlatform, assistant);
      const nextAll: ChatModelChoice[] = [...nextGrouped.personal, ...nextGrouped.platform];
      const currentKey = selectedKeyRef.current;
      if (currentKey && !nextAll.some(item => item.key === currentKey)) {
        choose('');
        setConsent(false);
        setAuthorization(null);
        setModelNotice('模型列表已刷新，原所选模型配置或价格版本已更新，请重新选择并确认。当前对话与草稿已保留。');
      }
    });
    return () => op.abort();
  }, [revision, actor, assistant]);
  useEffect(() => () => modelRequest.current?.abort(), []);

  const grouped = chatModelChoices(listing, platformCatalog, assistant);
  const allChoices: ChatModelChoice[] = [...grouped.personal, ...grouped.platform];
  const selectedChoice = allChoices.find(item => item.key === modelKey);
  const detail = archive.detail;
  const available = !!archive.node && !archive.relayDown;
  const conversationId = tempConvId;

  const savedHistory = temporary ? [] : detail?.messages ?? [];
  const shownLocal = local?.turns.slice(archive.pending?.kind === 'save' ? archive.pending.saved : 0) ?? [];
  const mergedDisplay = mergeDisplayTurns(savedHistory, unwritable, shownLocal);
  const recent = mergedDisplay.map(item => item.turn);
  const context = contextFor(recent, prompt);

  const selectedBudgetMinor = selectedChoice?.scope === 'platform'
    ? (budgetByModel[selectedChoice.key] ?? recommendedPlatformChargeMinor(selectedChoice.pricing, context?.messages ?? [], selectedChoice.quota))
    : 0;
  const maxChargeMinor = selectedChoice?.scope === 'platform' ? selectedBudgetMinor : 0;
  const requiredMinor = selectedChoice?.scope === 'platform' && context ? minimumPlatformChargeMinor(selectedChoice.pricing, context.messages) : 0;
  const currentBindingKey = selectedChoice && actor ? authorizationBindingKey({
    actor,
    conversationId,
    choice: selectedChoice,
    maxChargeMinor,
  }) : '';
  const validAuth = authorization && authorization.bindingKey === currentBindingKey && authorization.expiresAt > Date.now() + 5000 ? authorization : null;
  const authCoversContext = !!validAuth && (selectedChoice?.scope === 'personal' || validAuth.maxChargeMinor >= requiredMinor);

  const canStoreLocal = !!local && local.turns.some(turn => validChatMessage(turn.content));
  const checkingHistory = !temporary && (!!archive.selected && (!detail || !!detail.next_cursor));
  const sendingAllowed = !intent && (available || temporary) && !archive.busy && !archive.pending && !sending &&
    !attempt?.unknown && !checkingHistory;
  const authorizedOrConsented = authCoversContext || consent;
  const disabled = !sendingAllowed || !selectedChoice || !context || !authorizedOrConsented;
  const hasPrivateChanges = !!(prompt || local || unwritable.length > 0 || attempt?.unknown || archive.pending);
  const blocksJump = hasPrivateChanges || sending || !!edit;
  const seenHistoryIds = new Set<string>();
  const uniqueHistory = (archive.list?.items ?? []).filter(item => {
    if (seenHistoryIds.has(item.id)) return false;
    seenHistoryIds.add(item.id);
    return true;
  });

  useLayoutEffect(() => {
    if (previousDraftKey.current !== draftKey) {
      drafts.delete(previousDraftKey.current);
      previousDraftKey.current = draftKey;
    }
    if (hasPrivateChanges) {
      drafts.set(draftKey, {
        prompt,
        temporary,
        local,
        unwritable: unwritable.length ? unwritable : undefined,
        attempt: attempt?.unknown ? attempt : undefined,
        pending: archive.pending,
        selected: archive.selected,
        modelKey: modelKey || undefined,
        tempConvId,
        authorization: validAuth,
        budgetMinor: maxChargeMinor || undefined,
      });
    } else drafts.delete(draftKey);
  }, [archive.pending, archive.selected, attempt, draftKey, drafts, hasPrivateChanges, local, maxChargeMinor, modelKey, prompt, tempConvId, temporary, unwritable, validAuth]);
  useLayoutEffect(() => {
    const check = () => blocksJump || !!modelRequest.current;
    guard.current = check;
    return () => {if (guard.current === check) guard.current = null;};
  }, [blocksJump, guard]);

  useEffect(() => {
    if (!intent || intent.assistant !== assistant) return;
    if (intent.access.aborted || archive.node !== intent.node || blocksJump) {
      consume(intent);
      return;
    }
    if (archive.open(intent.id, intent)) {
      consume(intent);
      setTempConvId(intent.id);
      setTemporary(false);
      setUnwritable([]);
      setAttempt(undefined);
      setConsent(false);
      setAuthorization(null);
      setModelNotice('');
      setHistoryOpen(false);
      dialogue.current?.focus();
    }
  }, [archive, assistant, blocksJump, consume, intent]);

  // Reset consent/authorization whenever session, binding, scope, model, revision, price, or budget cap changes
  // (wait until model catalogs load so handoff authorization is preserved across the initial loading frame).
  const catalogsReady = listing !== undefined && platformCatalog !== undefined;
  useEffect(() => {
    setConsent(false);
    if (!catalogsReady) return;
    setAuthorization(current => current && current.bindingKey === currentBindingKey ? current : null);
  }, [currentBindingKey, archive.node, available, temporary, catalogsReady]);

  useEffect(() => {
    if (mergedDisplay.length && transcript.current) {
      transcript.current.scrollTop = transcript.current.scrollHeight;
    }
  }, [mergedDisplay.length]);

  function saved() {
    setLocal(undefined);
    setTemporary(false);
    setConfirmSave(null);
  }

  function handleUnwritable(info: UnwritableSaveInfo) {
    const priorSaved = temporary ? 0 : savedHistory.length;
    setLocal(undefined);
    setConfirmSave(null);
    if (info.saved > 0) setTemporary(false);
    if (info.unsaved.length > 0) {
      const turnNumber = Math.floor((priorSaved + info.saved + unwritable.reduce((s, g) => s + g.turns.length, 0)) / 2) + 1;
      setUnwritable(prev => [...prev, {
        afterSavedCount: priorSaved + info.saved,
        turnNumber,
        turns: info.unsaved,
        reason: info.code === 'chat_payload_too_large' ? '消息体积超限' : '旧节点不支持或消息超限',
      }]);
    }
  }

  function selectModel(nextKey: string) {
    choose(nextKey);
    setConsent(false);
    setModelNotice('');
    const nextChoice = allChoices.find(item => item.key === nextKey);
    if (nextChoice?.scope === 'platform' && !budgetByModel[nextKey]) {
      const initMinor = recommendedPlatformChargeMinor(nextChoice.pricing, context?.messages ?? [], nextChoice.quota);
      setBudgetByModel(prev => ({...prev, [nextKey]: initMinor}));
    }
  }

  async function send(event: FormEvent) {
    event.preventDefault();
    if (disabled || !selectedChoice || !context || modelRequest.current) return;
    const target = temporary ? local?.target ?? null : detail ? {id: detail.id, version: detail.version} : null;
    const sourceNode = archive.node;
    const operation = new AbortController();
    const signal = AbortSignal.any([operation.signal, primary.bindingSignal.current.signal]);
    modelRequest.current = operation;
    setSending(true);
    setModelNotice('');
    archive.clearReceipt();
    setAttempt(undefined);
    let id: string | undefined;
    try {
      if (!temporary) {
        const binding = await primary.refresh();
        if (signal.aborted) return;
        if (!binding || binding.node_id !== sourceNode || binding.status !== 'available' || !binding.guarded) {
          setModelNotice('主电脑状态已改变，本次尚未发送。');
          return;
        }
      }

      let activeAuth = validAuth;
      if (!activeAuth && selectedChoice.scope === 'platform') {
        const receipt = await modelServiceApi.createAuthorization({
          conversation_id: conversationId,
          model_service: {
            scope: 'platform',
            service_id: selectedChoice.serviceId,
            model_id: selectedChoice.modelId,
            revision: selectedChoice.revision,
          },
          consent: true,
          price_version: selectedChoice.pricing.price_version,
          max_charge_minor: maxChargeMinor,
        }, signal);
        if (signal.aborted) return;
        activeAuth = {
          bindingKey: currentBindingKey,
          id: receipt.id,
          expiresAt: Date.parse(receipt.expires_at),
          maxChargeMinor,
          priceVersion: selectedChoice.pricing.price_version,
        };
        setAuthorization(activeAuth);
      } else if (!activeAuth && selectedChoice.scope === 'personal') {
        try {
          const receipt = await modelServiceApi.createAuthorization({
            conversation_id: conversationId,
            model_service: {
              scope: 'personal',
              service_id: selectedChoice.serviceId,
              model_id: selectedChoice.modelId,
              revision: selectedChoice.revision,
            },
            consent: true,
            max_charge_minor: 0,
          }, signal);
          if (!signal.aborted) {
            activeAuth = {
              bindingKey: currentBindingKey,
              id: receipt.id,
              expiresAt: Date.parse(receipt.expires_at),
              maxChargeMinor: 0,
            };
            setAuthorization(activeAuth);
          }
        } catch (authError) {
          if (signal.aborted) return;
          if (!(authError instanceof ApiError && [404, 405, 501].includes(authError.status))) throw authError;
        }
      }

      id = createModelInferenceId();
      setAttempt({id, unknown: true});
      const result = await modelServiceApi.infer({
        purpose: 'chat',
        conversation_id: conversationId,
        model_service: {
          scope: selectedChoice.scope,
          service_id: selectedChoice.serviceId,
          model_id: selectedChoice.modelId,
          revision: selectedChoice.revision,
        },
        consent: true,
        ...(activeAuth ? {
          authorization: {
            id: activeAuth.id,
            ...(activeAuth.priceVersion !== undefined ? {price_version: activeAuth.priceVersion} : {}),
            max_charge_minor: activeAuth.maxChargeMinor,
          },
        } : {}),
        idempotency_key: id,
        messages: context.messages,
      }, signal);
      if (signal.aborted) return;
      const newPair: ModelInferenceTurn[] = [
        {role: 'user', content: prompt},
        {role: 'assistant', content: result.text},
      ];
      setPrompt('');
      setAttempt({id, unknown: false, usage: result.usage, billing: result.billing});
      if (selectedChoice.scope === 'platform') void cookieSession.check();
      setConsent(false);

      const pairSavable = newPair.every(turn => validChatMessage(turn.content));
      if (!pairSavable) {
        const turnNumber = Math.floor(mergedDisplay.length / 2) + 1;
        setUnwritable(prev => [...prev, {
          afterSavedCount: savedHistory.length,
          turnNumber,
          turns: newPair,
          reason: `回复 ${chatBytes(result.text).toLocaleString('zh-CN')} 字节，超过单条 24 KiB 上限`,
        }]);
        setModelNotice(`第 ${turnNumber} 轮回复超过主电脑单条 24 KiB 上限，完整内容保留在本页；后续较短轮次仍可继续保存。`);
      } else {
        const nextTurns = [...(local?.turns ?? []), ...newPair];
        setLocal({target, turns: nextTurns});
        if (!temporary) {
          await archive.save(target, nextTurns, saved, handleUnwritable);
        }
      }
    } catch (error) {
      if (signal.aborted) return;
      const classified = classifyInferenceError(error, id);
      if (classified.clearAuth) {
        setAuthorization(null);
        setConsent(false);
      }
      if (id && classified.unknownAttempt) {
        setAttempt({id, unknown: true});
      } else {
        setAttempt(undefined);
      }
      setModelNotice(classified.notice);
    } finally {
      if (modelRequest.current === operation) {
        modelRequest.current = null;
        if (!operation.signal.aborted) setSending(false);
      }
    }
  }

  async function checkReceipt() {
    if (!attempt || modelRequest.current) return;
    const operation = new AbortController();
    modelRequest.current = operation;
    const signal = AbortSignal.any([operation.signal, primary.bindingSignal.current.signal]);
    setSending(true);
    setModelNotice('');
    try {
      const result = await modelServiceApi.inferenceStatus(attempt.id, signal);
      if (!signal.aborted) {
        setAttempt({...attempt, status: result.status, usage: result.usage ?? attempt.usage, billing: result.billing ?? attempt.billing});
        if (result.billing) void cookieSession.check();
      }
    } catch {
      if (!signal.aborted) setModelNotice('暂未取得此编号的回执。处理状态与费用仍需稍后核对，请勿重复提交。');
    } finally {
      if (modelRequest.current === operation) {
        modelRequest.current = null;
        if (!operation.signal.aborted) setSending(false);
      }
    }
  }

  function newChat() {
    archive.reset();
    setLocal(undefined);
    setUnwritable([]);
    setPrompt('');
    setConsent(false);
    setAuthorization(null);
    setTempConvId(makeTempConversationId());
    setAttempt(undefined);
    setModelNotice('');
    setTemporary(false);
    setConfirmSave(null);
    setConfirmTemp(false);
    setEdit(undefined);
    setHistoryOpen(false);
    composer.current?.focus();
  }

  function commitEdit(event: FormEvent) {
    event.preventDefault();
    if (!detail || !edit || edit === 'new') return;
    const base = {id: detail.id, expected_version: detail.version, operation_id: crypto.randomUUID()};
    if (edit === 'delete') void archive.edit({kind: 'delete', ...base}, () => setEdit(undefined));
    if (edit === 'rename' && validTitle(title)) void archive.edit({kind: 'rename', title, ...base}, () => {setEdit(undefined); setTitle('');});
  }

  const primaryOnline = primary.view.device?.status === 'available' && primary.view.device.guarded;
  const modelsLoaded = listing !== undefined && platformCatalog !== undefined;
  const hasAnyModels = allChoices.length > 0;
  const unsavedNotice = unsavedRangeSummary(unwritable, archive.pending, shownLocal.length, temporary);

  return <section className="av-chat-page" aria-label={`${assistantName(assistant)} 对话`}>
    <div className="av-chat-inner">
      <header className="av-chat-topbar">
        <div className="av-chat-top-row">
          <Link className="av-back" href="/dashboard"><ArrowLeft size={16}/>工作台</Link>
          <nav className="av-assistant-switcher" aria-label="切换模型">
            {assistants.map(item => {
              const Icon = icons[item.id];
              return <Link key={item.id} href={`/dashboard/chat/${item.id}`}
                aria-current={item.id === assistant ? 'page' : undefined} className="av-switcher-pill">
                <Icon size={14} aria-hidden="true"/> {item.label}
              </Link>;
            })}
          </nav>
          <div className="av-chat-top-actions">
            <button type="button" className="av-chip-btn" disabled={sending || archive.busy}
              onClick={() => hasPrivateChanges ? setEdit('new') : newChat()}><Plus size={14}/> 新对话</button>
            <button type="button" className="av-chip-btn" aria-expanded={historyOpen} aria-controls="av-chat-history-drawer"
              onClick={() => setHistoryOpen(open => !open)}><History size={14}/> 历史</button>
          </div>
        </div>

        <div className="av-chat-status-strip">
          <button type="button" className="av-primary-toggle" aria-expanded={primaryExpanded} onClick={() => setPrimaryExpanded(v => !v)}>
            <span className={`av-status-dot${primaryOnline ? ' av-online' : ''}`} aria-hidden="true"/>
            <span role="status">{temporary ? '临时聊天（仅本页保留）' : `${primary.deviceName ? primary.deviceName + ' · ' : ''}${primarySummary(primary.view)}`}</span>
            <ChevronDown size={14} aria-hidden="true"/>
          </button>
          {!available && !temporary && !confirmTemp && <button type="button" className="av-chip-btn av-chip-accent" disabled={sending || !!archive.pending}
            onClick={() => setConfirmTemp(true)}>开启临时聊天</button>}
          {available && !temporary && detail && <span className="av-chat-thread-title" title={detail.title}>{detail.title}</span>}
        </div>

        {primaryExpanded && <div className="av-primary-expand">
          <p className="av-muted">{primaryOnline ? '主电脑在线，新对话自动保存至你的本机（单条上限 24 KiB）。' : '主电脑未就绪，可先使用临时聊天，稍后在设备中心连接 Windows 客户端。'}</p>
          <div className="av-chat-actions">
            <button type="button" className="av-chip-btn" disabled={primary.view.checking} onClick={() => void primary.refresh()}><RefreshCw size={13}/> 刷新主电脑</button>
            <Link className="av-chip-btn" href="/dashboard/devices">管理设备</Link>
            {available && !temporary && detail && <>
              <button type="button" className="av-chip-btn" disabled={archive.busy || sending || hasPrivateChanges} onClick={() => {setTitle(detail.title); setEdit('rename'); setPrimaryExpanded(false);}}>重命名会话</button>
              <button type="button" className="av-chip-btn" disabled={archive.busy || sending || hasPrivateChanges} onClick={() => {setEdit('delete'); setPrimaryExpanded(false);}}>删除会话</button>
            </>}
          </div>
        </div>}

        {historyOpen && <aside id="av-chat-history-drawer" className="av-chat-history-drawer" aria-label="本机聊天历史">
          <div className="av-chat-heading-row">
            <strong>{assistantName(assistant)} · 本机历史</strong>
            <div className="av-chat-actions">
              {available && <button type="button" className="av-chip-btn" disabled={archive.busy || sending} onClick={() => void archive.reload()}><RefreshCw size={13}/> 刷新</button>}
              <button type="button" className="av-icon" aria-label="关闭历史面板" onClick={() => setHistoryOpen(false)}><X size={16}/></button>
            </div>
          </div>
          {hasPrivateChanges && <p className="av-muted" role="status">当前有草稿或未保存内容，处理后再切换历史会话，避免丢稿。</p>}
          {!available ? <p className="av-muted" role="status">主电脑未连接，本机历史已锁定。可先开启临时聊天。</p> :
            !archive.list ? <p className="av-muted" role="status">{archive.error || '正在从主电脑读取…'}</p> :
            !uniqueHistory.length ? <p className="av-muted">此助手在主电脑上还没有会话记录。</p> :
            <ul className="av-history-list">{uniqueHistory.map(item => <li key={item.id}>
              <button type="button" aria-current={archive.selected === item.id ? 'true' : undefined}
                disabled={archive.busy || sending || hasPrivateChanges} onClick={() => {if (archive.open(item.id)) {setTempConvId(item.id); setHistoryOpen(false); setTemporary(false); setUnwritable([]); setEdit(undefined); dialogue.current?.focus();}}}>
                {item.title}
              </button>
            </li>)}</ul>}
          {archive.list?.next_cursor && <button type="button" className="av-chip-btn" disabled={archive.busy || sending} onClick={() => void archive.loadMore()}>加载更多会话</button>}
        </aside>}
      </header>

      <div className="av-chat-transcript" tabIndex={-1} aria-label="对话消息" ref={transcript}>
        {confirmTemp && !temporary && <div className="av-chat-warning">
          <p>开启临时聊天后，对话仅保留在当前页面，关闭页面会清除；主电脑恢复后可手动保存。</p>
          <div className="av-chat-actions">
            <button type="button" className="av-chip-btn" onClick={() => setConfirmTemp(false)}>取消</button>
            <button type="button" className="av-button av-primary av-btn-sm" onClick={() => {setTemporary(true); setConfirmTemp(false); composer.current?.focus();}}>确认开启临时聊天</button>
          </div>
        </div>}
        {archive.relayDown && !temporary && <div className="av-chat-warning">
          <p>主电脑历史连接中断。{local ? '未保存的对话保留在本页。' : ''}</p>
          <button type="button" className="av-chip-btn" disabled={archive.busy} onClick={() => void archive.reload()}>重新连接历史</button>
        </div>}
        {archive.error && <p className="av-error" role="alert">{archive.error}</p>}
        {unsavedNotice && !archive.pending && <p className="av-chat-warning" role="status">{unsavedNotice}</p>}
        {archive.receipt && <p className="av-chat-online" role="status">{archive.receipt}</p>}
        {archive.pending && <div className="av-chat-warning" role="status">
          <p>{archive.busy ? '正在等待主电脑落盘回执…' : '保存操作待核对，未保存内容仍留在本页。'}</p>
          {archive.pending.kind === 'save' && <p>已落盘 {archive.pending.saved} 条，未保存 {archive.pending.turns.length - archive.pending.saved} 条。</p>}
          <button type="button" className="av-chip-btn" disabled={!archive.node || archive.busy || !archive.canRetry}
            onClick={() => void archive.retry(archive.pending?.kind === 'save' ? saved : () => {setEdit(undefined); setTitle('');}, handleUnwritable)}>
            {archive.pending.request ? '用原操作编号继续' : '按最新版本继续保存'}
          </button>
        </div>}
        {edit === 'new' && <div className="av-chat-warning">
          <p>开始新对话将清除本页草稿、未保存内容和待核对编号。</p>
          <div className="av-chat-actions">
            <button type="button" className="av-chip-btn" onClick={() => setEdit(undefined)}>返回</button>
            <button type="button" className="av-button av-primary av-btn-sm" onClick={newChat}>清除并开始新对话</button>
          </div>
        </div>}
        {detail && !temporary && (edit === 'delete' || edit === 'rename') && <form className="av-chat-warning" onSubmit={commitEdit}>
          {edit === 'rename' ? <label>会话标题<input value={title} maxLength={240} onChange={event => setTitle(event.target.value)} disabled={!!archive.pending}/></label> :
            <p>确认从主电脑删除这个会话及全部消息？</p>}
          <div className="av-chat-actions">
            <button type="button" className="av-chip-btn" disabled={!!archive.pending} onClick={() => {setEdit(undefined); setTitle('');}}>返回</button>
            <button type="button" className="av-button av-primary av-btn-sm" disabled={archive.busy || !!archive.pending || edit === 'rename' && !validTitle(title)}>{edit === 'rename' ? '保存标题' : '确认删除会话'}</button>
          </div>
        </form>}

        {mergedDisplay.length > 0 ? <ol className="av-chat-messages" ref={dialogue as unknown as React.RefObject<HTMLOListElement>}>
          {mergedDisplay.map((entry, index) => <MessageBubble key={`msg-${index}`} message={entry.turn} label={assistantName(assistant)}
            local={entry.status !== 'saved'} tag={entry.status === 'unwritable' ? `未保存 · ${entry.reason}` : entry.status === 'local' ? '仅本页' : undefined}/>)}
        </ol> : <div className="av-chat-empty">
          <h2>{assistantName(assistant)}</h2>
          <p className="av-muted">选择个人模型（0 积分）或平台模型（按 Token 积分计费），在下方输入问题即可开始多轮对话。</p>
        </div>}

        {available && !temporary && detail?.next_cursor && <div className="av-chat-actions">
          <span className="av-muted">已显示 {detail.messages.length} 条历史。</span>
          <button type="button" className="av-chip-btn" disabled={archive.busy || sending} onClick={() => void archive.loadMessages()}>加载更多消息</button>
        </div>}
        {local && available && !archive.pending && !sending && canStoreLocal &&
          <div className="av-chat-warning">
            {confirmSave !== archive.node ? <button type="button" className="av-chip-btn" onClick={() => setConfirmSave(archive.node)}>保存本页对话到主电脑</button> : <>
              <p>将本页消息保存到{primary.deviceName ? `「${primary.deviceName}」` : '当前主电脑'}。</p>
              <div className="av-chat-actions">
                <button type="button" className="av-chip-btn" onClick={() => setConfirmSave(null)}>取消</button>
                <button type="button" className="av-button av-primary av-btn-sm" onClick={() => {
                  if (confirmSave === archive.node) {
                    const savable = local.turns.filter(turn => validChatMessage(turn.content));
                    void archive.save(local.target && detail?.id === local.target.id ? {id: detail.id, version: detail.version} : local.target, savable, saved, handleUnwritable);
                  }
                }}>确认保存</button>
              </div>
            </>}
          </div>}

        {modelNotice && <p role="alert" className="av-error av-chat-notice">{modelNotice}</p>}
        {attempt && <section className="av-chat-receipt" aria-label="模型用量与结算回执">
          <div className="av-chat-actions">
            {attempt.usage && <span>用量：{attempt.usage.input_tokens} 输入 / {attempt.usage.output_tokens} 输出 / {attempt.usage.total_tokens} tokens</span>}
            {attempt.billing ? <>
              <span>{billingStatusLabels[attempt.billing.status]}</span>
              {attempt.billing.charged_minor !== null && <strong>实扣 {minorPoints(attempt.billing.charged_minor)}</strong>}
              {attempt.billing.held_minor > 0 && <span>暂冻 {minorPoints(attempt.billing.held_minor)}</span>}
              <span>价格 v{attempt.billing.price_version}</span>
            </> : !attempt.unknown && <span>个人模型 · 平台 0 积分</span>}
          </div>
          {attempt.unknown && <div className="av-chat-actions">
            <small className="av-muted">请求编号 <code>{attempt.id}</code>（回执仅含用量与结算，不返回正文）</small>
            {attempt.status && <small role="status">状态：{attempt.status === 'confirmed' ? '已确认' : attempt.status === 'pending' ? '处理中' : '待核实'}</small>}
            <button type="button" className="av-chip-btn" disabled={sending} onClick={() => void checkReceipt()}>只读核对回执</button>
            <button type="button" className="av-chip-btn" disabled={sending} onClick={() => {setAttempt(undefined); setPrompt(''); setModelNotice('');}}>清除并继续</button>
          </div>}
        </section>}
      </div>

      <form className="av-chat-composer-dock" onSubmit={send}>
        <div className="av-chat-model-row">
          <select aria-label="选择模型" value={modelKey} onChange={event => selectModel(event.target.value)}
            disabled={!hasAnyModels || sending || !!attempt?.unknown}>
            <option value="">{!modelsLoaded ? '正在读取模型…' : hasAnyModels ? '请选择模型（不自动选择收费模型）' : '暂无可用模型'}</option>
            {grouped.personal.length > 0 && <optgroup label="我的模型（个人 Key · 0 积分）">
              {grouped.personal.map(item => <option key={item.key} value={item.key}>
                {item.modelName} · {item.serviceName}（个人 Key · 0 积分）
              </option>)}
            </optgroup>}
            {grouped.platform.length > 0 && <optgroup label="平台模型（按 Token 积分计费）">
              {grouped.platform.map(item => <option key={item.key} value={item.key}>
                {item.name}（输入 {formatMinorRate(item.pricing.input_minor_per_1k)} · 输出 {formatMinorRate(item.pricing.output_minor_per_1k)}）
              </option>)}
            </optgroup>}
          </select>
          <button type="button" className="av-chip-btn" disabled={sending} onClick={() => setRevision(v => v + 1)} aria-label="刷新模型列表"><RefreshCw size={14}/></button>
          <Link className="av-chip-btn" href={searchModels} target="_blank" rel="noopener">配置个人 Key</Link>
        </div>

        {modelsError && <p className="av-error av-chat-mini" role="alert">无法读取模型列表，请刷新重试。</p>}

        {selectedChoice && <PlatformBudgetBar
          choice={selectedChoice}
          messages={context?.messages ?? []}
          budgetMinor={selectedBudgetMinor}
          onBudgetChange={minor => {
            setBudgetByModel(prev => ({...prev, [selectedChoice.key]: minor}));
            setAuthorization(null);
            setConsent(false);
          }}
          validAuth={validAuth}
          consent={consent}
          onConsentChange={setConsent}
          disabled={!sendingAllowed || !context || !!edit}
        />}

        <div className="av-chat-input-box">
          <textarea id="av-chat-prompt" ref={composer} rows={2} aria-label="输入聊天消息" aria-describedby="av-chat-bytes"
            value={prompt} maxLength={CHAT_MESSAGE_MAX_BYTES} placeholder={sendingAllowed ? '输入问题，Enter 发送，Shift+Enter 换行…' : '请先开启临时聊天或等待主电脑就绪…'}
            disabled={!sendingAllowed || !!edit}
            onCompositionStart={() => setComposing(true)}
            onCompositionEnd={() => setComposing(false)}
            onChange={event => setPrompt(event.target.value)}
            onKeyDown={event => {
              if (chatEnterSends({key: event.key, shiftKey: event.shiftKey, altKey: event.altKey, ctrlKey: event.ctrlKey, metaKey: event.metaKey, isComposing: event.nativeEvent.isComposing, keyCode: event.keyCode}, composing)) {
                event.preventDefault();
                if (!disabled) event.currentTarget.form?.requestSubmit();
              }
            }}/>
          <button type="submit" className="av-button av-primary av-chat-send-btn" disabled={disabled || !!edit} aria-label="发送消息">
            <Send size={16}/> {sending ? '发送中…' : '发送'}
          </button>
        </div>

        <div className="av-chat-dock-foot">
          <span id="av-chat-bytes" className={chatBytes(prompt) > CHAT_MESSAGE_MAX_BYTES ? 'av-error' : 'av-muted'}>
            {chatBytes(prompt)} / 24,576 字节{context ? ` · 本次外发 ${context.messages.length} 条` : ''}
          </span>
          <span className="av-muted">Enter 发送 · Shift+Enter 换行</span>
        </div>
      </form>
    </div>
  </section>;
}

function MessageBubble({message, label, local = false, tag}: {message: ModelInferenceTurn; label: string; local?: boolean; tag?: string}) {
  const [copied, setCopied] = useState<'idle' | 'ok' | 'fail'>('idle');
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(message.content);
      setCopied('ok');
      window.setTimeout(() => setCopied('idle'), 2000);
    } catch {
      setCopied('fail');
    }
  };
  return <li className={message.role === 'user' ? 'av-chat-user' : 'av-chat-assistant'}>
    <div className="av-chat-msg-head">
      <span><strong>{message.role === 'user' ? '你' : label}</strong>{(local || tag) && <small> · {tag ?? '仅本页'}</small>}</span>
      <button type="button" className="av-chat-copy" onClick={() => void copy()} aria-label="复制消息内容">
        {copied === 'ok' ? <><Check size={13}/> 已复制</> : copied === 'fail' ? '复制失败' : <><Copy size={13}/> 复制</>}
      </button>
    </div>
    {message.role === 'assistant' ? <ChatContent text={message.content}/> : <p>{message.content}</p>}
  </li>;
}
