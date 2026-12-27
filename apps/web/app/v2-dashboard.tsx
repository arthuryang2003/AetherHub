'use client';

import {ArrowLeft, ArrowRight, AudioWaveform, Bot, Boxes, Check, Copy, Cpu, FileSpreadsheet, FileText, LayoutGrid, Monitor, Plus, RefreshCw, Search, ShieldCheck, Sparkles} from 'lucide-react';
import Link from 'next/link';
import {useRouter, useSearchParams} from 'next/navigation';
import {Suspense, useEffect, useLayoutEffect, useRef, useState, type ReactNode} from 'react';
import {api, ApiError, body, cookieSession, displayPoints, minorPoints, points, STATUS_TEXT, when, type App, type Instance, type Recommendation, type RecommendationCandidate} from './api-client';
import {ChatContent} from './chat-content';
import {chatEnterSends} from './chat-policy';
import {AssistantCenter, ChatWorkspace} from './v2-chat-workspace';
import {allChatModelChoices, assistantForChoice, authorizationBindingKey, CHAT_MESSAGE_MAX_BYTES, chatBytes, contextFor, isAssistant, validChatMessage, type Assistant, type ChatModelChoice} from './v2-chat-policy';
import {PrimarySettings, primarySummary, usePrimary} from './chat-primary';
import {useChatArchive, type UnwritableSaveInfo} from './chat-archive';
import {
  billingStatusLabels, classifyInferenceError, mergeDisplayTurns, PlatformBudgetBar, unsavedRangeSummary,
  type CachedAuthorization, type ChatAttempt, type LocalTurn, type UnwritableTurnGroup,
} from './chat-session-shared';
import {useRecentChatNavigation} from './recent-chat';
import {appDetail, categoryName, categoryOf} from './catalog';
import {createModelInferenceId, modelServiceApi, type ModelInferenceTurn, type ModelServiceListing, type PlatformCatalogListing} from './model-service-client';
import {formatMinorRate, minimumPlatformChargeMinor, recommendedPlatformChargeMinor} from './model-service-policy';
import {ModelServiceWorkspace} from './model-service-workspace';
import {NodeWorkspace} from './node-workspace';
import {OwnGpuExperience} from './own-gpu-experience';
import {OwnGpuWorkspace} from './own-gpu-workspace';
import {PointsWallet} from './points-wallet';
import {RunOutput} from './run-display';
import {FreePreview, type Draft} from './workbench';
import {useConsole, useMarketPosition} from './v2-console';
import {loadRecent, recentStatus, releaseStatus, useCatalog, useResource, type RecentPage, type RunDetail} from './v2-data';
import {useV2Session} from './v2-session';
import {emptyDraft, TemplateWorkbench} from './v2-template';
import {prefillDraft, taskAppName, workflowFor} from './v2-workflow-policy';

const titles: Record<string, string> = {new: '新任务', 'my-apps': '我的应用', runs: '运行记录', devices: '设备中心',
  models: '模型服务', wallet: '积分与账单', account: '账户设置', chat: 'AI 助手'};
const appPath = (id: string) => `/dashboard/apps/${encodeURIComponent(id)}`;
const runPath = (id: string) => `/dashboard/runs/${encodeURIComponent(id)}`;
const usesGpu = (app: App) => app.id === 'livetalking' || app.execution === 'user_node';

function Feedback({children, action, label = '重试', alert = false}: {children: ReactNode; action?: () => void; label?: string; alert?: boolean}) {
  return <div className="av-card av-feedback"><p role={alert ? 'alert' : 'status'}>{children}</p>
    {action && <button className="av-button" onClick={action}>{label}</button>}</div>;
}

export function DashboardPage({section, id}: {section: string; id?: string}) {
  const {actor, session, phase, signIn, capabilities} = useV2Session();
  const consoleState = useConsole();
  const primary = usePrimary();
  const [missingWalletActor, setMissingWalletActor] = useState<string>();
  if (section === 'market') return <MarketPage/>;
  if (section === 'apps' && id) return <Suspense fallback={<Feedback>正在读取应用…</Feedback>}><AppPage key={id} id={id}/></Suspense>;
  if (section === 'devices') return <div className="av-page"><NodeWorkspace key={actor ?? 'guest'} signedIn={!!session}
    signIn={() => signIn(() => {})} showPairFirst={false} sessionPhase={phase} ownedGPUAvailable={capabilities?.owned_gpu_available === true}
    reportDevices={consoleState.reportDevices} recheckPrimary={primary.recheckBinding} primarySettings={actor ? <PrimarySettings devices={consoleState.deviceItems}/> : undefined}/></div>;
  if (!session) return <section className="av-page"><h1>{titles[section]}</h1>
    {phase === 'restoring' ? <Feedback>正在恢复登录…</Feedback> :
      phase === 'unavailable' ? <Feedback alert action={() => void cookieSession.restore()}>暂时无法确认登录状态。</Feedback> :
      <Feedback action={() => signIn(() => {})} label="邮箱登录">登录后即可使用这个工作区。</Feedback>}
  </section>;
  if (section === 'new') return <NewTask/>;
  if (section === 'my-apps') return <MyApps/>;
  if (section === 'models') return <div className="av-page"><ModelServiceWorkspace/></div>;
  if (section === 'wallet') return <div className="av-page">{actor && missingWalletActor === actor ? <LedgerPage/> :
    <PointsWallet key={actor} registrationAvailable={capabilities?.public_registration_available} touch={() => void cookieSession.check()}
      onUnavailable={() => setMissingWalletActor(actor)}/>}</div>;
  if (section === 'account') return <AccountPage/>;
  if (section === 'runs') return id ? <RunPageDetail key={id} id={id}/> : <History key={consoleState.revision}/>;
  return isAssistant(id) ? <ChatWorkspace assistant={id}/> : <AssistantCenter/>;
}

const examples = [
  ['GPT / Gemini', '对比 GPT 与 Gemini 在产品文案与数据分析上的适用场景，给出三点建议'],
  ['商品文案', '为 500 mL 户外水杯整理三个卖点并写一段上架文案'],
  ['数据分析', '帮我准备一份 CSV 销售明细检查清单，重点看合计与异常值'],
  ['文档整理', '整理本周新品上线准备事项和验收清单'],
];

const quickApps = [
  {href: '/dashboard/chat/gpt', label: 'GPT', tag: '模型', icon: Bot},
  {href: '/dashboard/chat/gemini', label: 'Gemini', tag: '模型', icon: Sparkles},
  {href: '/dashboard/apps/copywriter', label: '商品文案', tag: 'CPU', icon: FileText},
  {href: '/dashboard/apps/csv-insights', label: 'CSV 分析', tag: 'CPU', icon: FileSpreadsheet},
  {href: '/dashboard/apps/knowledge-digest', label: '知识检索', tag: 'CPU', icon: Search},
  {href: '/dashboard/devices#local-tasks', label: '本地文本摘要', tag: '本机', icon: Monitor},
  {href: '/dashboard/market', label: '应用市场', tag: '全部', icon: LayoutGrid},
];

const makeDirectConversationId = () => `dash_${crypto.randomUUID().replace(/-/g, '')}`;

function DirectBubble({message, modelLabel, tag}: {message: ModelInferenceTurn; modelLabel: string; tag?: string}) {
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
  return <li className={message.role === 'user' ? 'av-direct-user' : 'av-direct-assistant'}>
    <div className="av-direct-msg-head">
      <span><strong>{message.role === 'user' ? '你' : modelLabel}</strong>{tag && <small> · {tag}</small>}</span>
      <button type="button" className="av-direct-copy" onClick={() => void copy()} aria-label="复制消息内容">
        {copied === 'ok' ? <><Check size={13}/> 已复制</> : copied === 'fail' ? '复制失败' : <><Copy size={13}/> 复制</>}
      </button>
    </div>
    {message.role === 'assistant' ? <ChatContent text={message.content}/> : <p>{message.content}</p>}
  </li>;
}

function NewTask() {
  const router = useRouter();
  const {actor} = useV2Session();
  const primary = usePrimary();
  const {drafts, guard} = useRecentChatNavigation();
  const {query, setQuery, putDraft} = useConsole();
  const catalog = useCatalog();
  const {items = []} = catalog.data ?? {};
  const [listing, setListing] = useState<ModelServiceListing>();
  const [platformCatalog, setPlatformCatalog] = useState<PlatformCatalogListing>();
  const [modelsError, setModelsError] = useState(false);
  const [modelRevision, setModelRevision] = useState(0);
  const [selection, setSelection] = useState('');
  const [consent, setConsent] = useState(false);
  const [authorization, setAuthorization] = useState<CachedAuthorization | null>(null);
  const [budgetByModel, setBudgetByModel] = useState<Record<string, number>>({});
  const [conversationId, setConversationId] = useState(makeDirectConversationId);
  const [temporary, setTemporary] = useState(false);
  const [confirmTemp, setConfirmTemp] = useState(false);
  const [confirmSave, setConfirmSave] = useState<string | null>(null);
  const [confirmReset, setConfirmReset] = useState(false);
  const [pendingSwitch, setPendingSwitch] = useState<string | null>(null);
  const [local, setLocal] = useState<LocalTurn | undefined>();
  const [unwritable, setUnwritable] = useState<UnwritableTurnGroup[]>([]);
  const [attempt, setAttempt] = useState<ChatAttempt>();
  const [modelNotice, setModelNotice] = useState('');
  const [sending, setSending] = useState(false);
  const [example, setExample] = useState<number | null>(null);
  const [candidates, setCandidates] = useState<RecommendationCandidate[]>([]);
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const [composing, setComposing] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const operation = useRef<AbortController | null>(null);
  const modelRequest = useRef<AbortController | null>(null);
  const selectionRef = useRef(selection);
  const transcriptRef = useRef<HTMLOListElement>(null);
  const recommendedIntent = useRef('');

  useEffect(() => {
    selectionRef.current = selection;
  }, [selection]);

  useEffect(() => () => {
    operation.current?.abort();
    modelRequest.current?.abort();
  }, []);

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
      const nextGrouped = allChatModelChoices(nextPersonal, nextPlatform);
      const nextAll: ChatModelChoice[] = [...nextGrouped.personal, ...nextGrouped.platform];
      const currentKey = selectionRef.current;
      if (currentKey && !currentKey.startsWith('app:') && !nextAll.some(item => item.key === currentKey)) {
        setSelection('');
        setConsent(false);
        setAuthorization(null);
        setModelNotice('模型列表已刷新，原所选模型配置或价格版本已更新，请重新选择并确认。当前对话与草稿已保留。');
      }
    });
    return () => op.abort();
  }, [modelRevision, actor]);

  const grouped = allChatModelChoices(listing, platformCatalog);
  const allChoices: ChatModelChoice[] = [...grouped.personal, ...grouped.platform];
  const selectedChoice = allChoices.find(item => item.key === selection);
  const selectedAppId = selection.startsWith('app:') ? selection.slice(4) : '';
  const activeAssistant: Assistant = selectedChoice ? assistantForChoice(selectedChoice) : 'gpt';
  const archive = useChatArchive(activeAssistant);
  const available = !!archive.node && !archive.relayDown;
  const detail = archive.detail;
  const activeConversationId = conversationId;

  const savedHistory = temporary ? [] : detail?.messages ?? [];
  const shownLocal = local?.turns.slice(archive.pending?.kind === 'save' ? archive.pending.saved : 0) ?? [];
  const mergedDisplay = mergeDisplayTurns(savedHistory, unwritable, shownLocal);
  const recent = mergedDisplay.map(item => item.turn);
  const context = selectedChoice ? contextFor(recent, query) : null;

  const selectedBudgetMinor = selectedChoice?.scope === 'platform'
    ? (budgetByModel[selectedChoice.key] ?? recommendedPlatformChargeMinor(selectedChoice.pricing, context?.messages ?? [], selectedChoice.quota))
    : 0;
  const maxChargeMinor = selectedChoice?.scope === 'platform' ? selectedBudgetMinor : 0;
  const requiredMinor = selectedChoice?.scope === 'platform' && context ? minimumPlatformChargeMinor(selectedChoice.pricing, context.messages) : 0;
  const currentBindingKey = selectedChoice && actor ? authorizationBindingKey({
    actor,
    conversationId: activeConversationId,
    choice: selectedChoice,
    maxChargeMinor,
  }) : '';
  const validAuth = authorization && authorization.bindingKey === currentBindingKey && authorization.expiresAt > Date.now() + 5000 ? authorization : null;
  const authCoversContext = !!validAuth && (selectedChoice?.scope === 'personal' || validAuth.maxChargeMinor >= requiredMinor);
  const authorizedOrConsented = authCoversContext || consent;
  const storageReady = available || temporary;
  const hasUnsavedOrDraft = !!(query.trim() || local || unwritable.length > 0 || attempt?.unknown || archive.pending || mergedDisplay.length > 0);
  const canStoreLocal = !!local && local.turns.some(turn => validChatMessage(turn.content));

  useLayoutEffect(() => {
    const check = () => !!(query.trim() || local || unwritable.length > 0 || attempt?.unknown || archive.pending || sending);
    guard.current = check;
    return () => {if (guard.current === check) guard.current = null;};
  }, [archive.pending, attempt, guard, local, query, sending, unwritable.length]);

  useEffect(() => {
    setConfirmSave(null);
  }, [archive.node, primary.view.generation]);

  const catalogsReady = listing !== undefined && platformCatalog !== undefined;
  useEffect(() => {
    setConsent(false);
    if (!catalogsReady) return;
    setAuthorization(current => current && current.bindingKey === currentBindingKey ? current : null);
  }, [currentBindingKey, archive.node, available, temporary, catalogsReady]);

  useEffect(() => {
    if (mergedDisplay.length && transcriptRef.current) {
      transcriptRef.current.scrollTop = transcriptRef.current.scrollHeight;
    }
  }, [mergedDisplay.length]);

  function open(id: string, intent: string, prefill?: Partial<Draft>) {
    const app = items.find(item => item.id === id);
    if (!app) return;
    putDraft(id, current => prefillDraft(app, current ?? emptyDraft, intent, prefill));
    router.push(appPath(id));
  }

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

  function applyOption(nextValue: string, clearConversation = false) {
    if (clearConversation) {
      archive.reset();
      setLocal(undefined);
      setUnwritable([]);
      setAttempt(undefined);
      setTemporary(false);
      setConfirmTemp(false);
      setConfirmSave(null);
      setConfirmReset(false);
      setConversationId(makeDirectConversationId());
    }
    setPendingSwitch(null);
    setSelection(nextValue);
    setMessage('');
    setModelNotice('');
    setConsent(false);
    setAuthorization(null);
    const nextChoice = allChoices.find(item => item.key === nextValue);
    if (nextChoice?.scope === 'platform' && !budgetByModel[nextValue]) {
      const nextContext = clearConversation ? [] : (context?.messages ?? []);
      const initMinor = recommendedPlatformChargeMinor(nextChoice.pricing, nextContext, nextChoice.quota);
      setBudgetByModel(prev => ({...prev, [nextValue]: initMinor}));
    }
  }

  function selectOption(nextValue: string) {
    const nextChoice = allChoices.find(item => item.key === nextValue);
    const nextAssistant: Assistant | null = nextChoice ? assistantForChoice(nextChoice) : null;
    const hasConversation = mergedDisplay.length > 0 || !!archive.selected || !!local || unwritable.length > 0 || !!archive.pending;
    if (hasConversation && nextAssistant !== activeAssistant) {
      setPendingSwitch(nextValue);
      return;
    }
    applyOption(nextValue, false);
  }

  function resetDirectChat() {
    if (sending) return;
    archive.reset();
    setLocal(undefined);
    setUnwritable([]);
    setAttempt(undefined);
    setModelNotice('');
    setConsent(false);
    setAuthorization(null);
    setTemporary(false);
    setConfirmTemp(false);
    setConfirmSave(null);
    setConfirmReset(false);
    setPendingSwitch(null);
    setConversationId(makeDirectConversationId());
    setQuery('');
    input.current?.focus();
  }

  function openFullscreenChat() {
    const targetAssistant = activeAssistant;
    const handoffKey = `${targetAssistant}:${primary.view.lastBinding ?? ''}`;
    drafts.set(handoffKey, {
      prompt: query,
      temporary,
      local,
      unwritable: unwritable.length ? unwritable : undefined,
      attempt,
      pending: archive.pending,
      selected: archive.selected,
      modelKey: selectedChoice?.key,
      tempConvId: conversationId,
      authorization: validAuth,
      budgetMinor: maxChargeMinor || undefined,
    });
    router.push(`/dashboard/chat/${targetAssistant}`);
  }

  async function sendDirectChat() {
    if (!selectedChoice || !context || !storageReady || sending || archive.busy || !!archive.pending || attempt?.unknown || !authorizedOrConsented || modelRequest.current) return;
    const text = query;
    const target = temporary ? local?.target ?? null : detail ? {id: detail.id, version: detail.version} : null;
    const sourceNode = archive.node;
    const op = new AbortController();
    const signal = AbortSignal.any([op.signal, primary.bindingSignal.current.signal]);
    modelRequest.current = op;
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
          setModelNotice('主电脑状态已改变，本次尚未发送。草稿已保留。');
          return;
        }
      }

      let activeAuth = validAuth;
      if (!activeAuth && selectedChoice.scope === 'platform') {
        const receipt = await modelServiceApi.createAuthorization({
          conversation_id: activeConversationId,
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
            conversation_id: activeConversationId,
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
        conversation_id: activeConversationId,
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
        {role: 'user', content: text},
        {role: 'assistant', content: result.text},
      ];
      setQuery('');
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
      if (modelRequest.current === op) {
        modelRequest.current = null;
        if (!op.signal.aborted) setSending(false);
      }
    }
  }

  async function checkDirectReceipt() {
    if (!attempt || modelRequest.current) return;
    const op = new AbortController();
    modelRequest.current = op;
    setSending(true);
    setModelNotice('');
    try {
      const result = await modelServiceApi.inferenceStatus(attempt.id, op.signal);
      if (!op.signal.aborted) {
        setAttempt({...attempt, status: result.status, usage: result.usage ?? attempt.usage, billing: result.billing ?? attempt.billing});
        if (result.billing) void cookieSession.check();
      }
    } catch {
      if (!op.signal.aborted) setModelNotice('暂未取得此编号的回执。处理状态与费用仍需稍后核对，请勿重复提交。');
    } finally {
      if (modelRequest.current === op) {
        modelRequest.current = null;
        if (!op.signal.aborted) setSending(false);
      }
    }
  }

  function submitPrimary() {
    const text = query.trim();
    if (selectedChoice) {
      void sendDirectChat();
      return;
    }
    if (selectedAppId) {
      open(selectedAppId, text);
      return;
    }
    setMessage('请先选择个人模型、平台模型或站内应用，系统不会自动选择收费模型。');
  }

  async function recommend() {
    const text = query.trim();
    if (!text || !catalog.data || operation.current) return;
    const controller = new AbortController();
    operation.current = controller;
    setBusy(true);
    setMessage('');
    setCandidates([]);
    try {
      const result = await api<Recommendation>('/assist/recommend', {
        ...body({query: text}), signal: AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]),
      });
      if (controller.signal.aborted) return;
      if (!['exact', 'choices', 'none'].includes(result.match) || !Array.isArray(result.candidates)) throw new Error('Invalid recommendation');
      const choices = result.candidates.filter(item => items.some(app => app.id === item?.app_id) &&
        typeof item.reason === 'string' && item.prefill && typeof item.prefill === 'object').slice(0, 3);
      if (result.match === 'exact' && choices.length === 1) open(choices[0].app_id, text, choices[0].prefill);
      else if (result.match === 'choices' && choices.length) {recommendedIntent.current = text; setCandidates(choices);}
      else setMessage('没有匹配的应用。可以直接在下方选择模型开始对话，或手动选择应用。');
    } catch {
      if (!controller.signal.aborted) setMessage('推荐暂时不可用。已保留原稿，可以直接选择模型对话或手动选择应用。');
    } finally {
      if (!controller.signal.aborted) {operation.current = null; setBusy(false);}
    }
  }

  const modelsLoaded = listing !== undefined && platformCatalog !== undefined;
  const canSubmitModel = !!selectedChoice && !!context && storageReady && !sending && !archive.busy && !archive.pending && !attempt?.unknown && authorizedOrConsented;
  const canSubmitApp = !!selectedAppId && !busy && !!catalog.data;
  const canSubmit = selectedChoice ? canSubmitModel : canSubmitApp;
  const modelLabel = selectedChoice ? (selectedChoice.scope === 'platform' ? selectedChoice.name : selectedChoice.modelName) : 'AI 助手';
  const activeThread = mergedDisplay.length > 0;
  const unsavedNotice = unsavedRangeSummary(unwritable, archive.pending, shownLocal.length, temporary);

  return <section className={`av-new${activeThread ? ' av-new-active' : ''}`}><div>
    {!activeThread && <>
      <h1>今天想完成什么？交给 <em>AetherHub</em></h1>
      <p className="av-new-sub">直接选择 GPT / Gemini 个人模型（0 积分）或平台模型（按 Token 计费），或切换普通 CPU 应用。</p>
      <div className="av-chips">{examples.map(([label], i) => <button type="button" className="av-chip" key={label}
        aria-expanded={example === i} onClick={() => setExample(value => value === i ? null : i)}>{label}</button>)}</div>
      {example !== null && <button type="button" className="av-button av-example" onClick={() => {setQuery(examples[example][1]); input.current?.focus();}}>{examples[example][1]}</button>}
    </>}

    {selectedChoice && !available && !temporary && <div className="av-direct-primary-bar">
      <span role="status">{primary.deviceName ? `${primary.deviceName} · ` : ''}{primarySummary(primary.view)}</span>
      {!confirmTemp ? <button type="button" className="av-chip-btn av-chip-accent" disabled={sending || !!archive.pending}
        onClick={() => setConfirmTemp(true)}>开启临时聊天</button> : <div className="av-direct-thread-actions">
        <span>仅本页保留，不自动写入后台或本地</span>
        <button type="button" className="av-chip-btn" onClick={() => setConfirmTemp(false)}>取消</button>
        <button type="button" className="av-button av-primary av-btn-sm" onClick={() => {setTemporary(true); setConfirmTemp(false); input.current?.focus();}}>确认开启临时聊天</button>
      </div>}
    </div>}

    {activeThread && <section className="av-direct-thread" aria-label="工作台对话">
      <div className="av-direct-thread-head">
        <span>{temporary ? `临时聊天（仅本页保留 · ${modelLabel}）` : `${primary.deviceName ? primary.deviceName + ' · ' : ''}主电脑历史流 · ${modelLabel}`}</span>
        <div className="av-direct-thread-actions">
          <button type="button" className="av-chip" disabled={sending} onClick={() => hasUnsavedOrDraft ? setConfirmReset(true) : resetDirectChat()}><Plus size={14}/> 新对话</button>
          <button type="button" className="av-chip" disabled={sending} onClick={openFullscreenChat}>全屏对话</button>
        </div>
      </div>
      {confirmReset && <div className="av-chat-warning">
        <p>开始新对话将清除本页草稿和未保存内容。</p>
        <div className="av-direct-thread-actions">
          <button type="button" className="av-chip-btn" onClick={() => setConfirmReset(false)}>返回</button>
          <button type="button" className="av-button av-primary av-btn-sm" onClick={resetDirectChat}>清除并开始新对话</button>
        </div>
      </div>}
      {pendingSwitch !== null && <div className="av-chat-warning" role="status">
        <p>当前对话属于当前助手历史流。切换到其他助手或应用将开始新会话，不会自动转移或丢弃当前草稿，请选择操作：</p>
        <div className="av-direct-thread-actions">
          <button type="button" className="av-chip-btn" onClick={() => setPendingSwitch(null)}>保持当前对话</button>
          <button type="button" className="av-chip-btn" onClick={() => {setPendingSwitch(null); openFullscreenChat();}}>去全屏继续当前对话</button>
          <button type="button" className="av-button av-primary av-btn-sm" onClick={() => applyOption(pendingSwitch, true)}>开启新会话并切换</button>
        </div>
      </div>}
      {archive.error && <p className="av-error av-direct-notice" role="alert">{archive.error}</p>}
      {archive.receipt && <p className="av-chat-online av-direct-notice" role="status">{archive.receipt}</p>}
      {unsavedNotice && !archive.pending && <p className="av-chat-warning av-direct-notice" role="status">{unsavedNotice}</p>}
      {archive.pending && <div className="av-chat-warning" role="status">
        <p>{archive.busy ? '正在等待主电脑落盘回执…' : '保存操作待核对，未保存内容仍留在本页。'}</p>
        {archive.pending.kind === 'save' && <p>已落盘 {archive.pending.saved} 条，未保存 {archive.pending.turns.length - archive.pending.saved} 条。</p>}
        <button type="button" className="av-chip-btn" disabled={!archive.node || archive.busy || !archive.canRetry}
          onClick={() => void archive.retry(saved, handleUnwritable)}>
          {archive.pending.request ? '用原操作编号继续' : '按最新版本继续保存'}
        </button>
      </div>}
      {local && available && !archive.pending && !sending && canStoreLocal && <div className="av-chat-warning">
        {confirmSave !== archive.node ? <button type="button" className="av-chip-btn" onClick={() => setConfirmSave(archive.node)}>保存本页对话到主电脑</button> : <>
          <p>将本页消息保存到{primary.deviceName ? `「${primary.deviceName}」` : '当前主电脑'}。</p>
          <div className="av-direct-thread-actions">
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
      <ol className="av-direct-messages" ref={transcriptRef}>
        {mergedDisplay.map((entry, index) => <DirectBubble key={`dash-turn-${index}`} message={entry.turn} modelLabel={modelLabel}
          tag={entry.status === 'unwritable' ? `未保存 · ${entry.reason}` : entry.status === 'local' ? '仅本页' : undefined}/>)}
      </ol>
    </section>}

    {modelNotice && <p role="alert" className="av-error av-direct-notice">{modelNotice}</p>}
    {attempt && <section className="av-direct-receipt" aria-label="模型用量与结算回执">
      <div className="av-direct-receipt-row">
        {attempt.usage && <span>用量：{attempt.usage.input_tokens} 输入 / {attempt.usage.output_tokens} 输出 / {attempt.usage.total_tokens} tokens</span>}
        {attempt.billing ? <>
          <span>{billingStatusLabels[attempt.billing.status]}</span>
          {attempt.billing.charged_minor !== null && <strong>实扣 {minorPoints(attempt.billing.charged_minor)}</strong>}
          {attempt.billing.held_minor > 0 && <span>暂冻 {minorPoints(attempt.billing.held_minor)}</span>}
          <span>价格 v{attempt.billing.price_version}</span>
        </> : !attempt.unknown && <span>个人模型 · 平台 0 积分</span>}
      </div>
      {attempt.unknown && <div className="av-direct-receipt-row">
        <small className="av-muted">请求编号 <code>{attempt.id}</code>（回执仅含用量与结算，不返回正文）</small>
        {attempt.status && <small role="status">状态：{attempt.status === 'confirmed' ? '已确认' : attempt.status === 'pending' ? '处理中' : '待核实'}</small>}
        <button type="button" className="av-chip" disabled={sending} onClick={() => void checkDirectReceipt()}>只读核对回执</button>
        <button type="button" className="av-chip" disabled={sending} onClick={() => {setAttempt(undefined); setQuery(''); setModelNotice('');}}>清除并继续</button>
      </div>}
    </section>}

    <form className="av-composer" onSubmit={event => {
      event.preventDefault();
      if (canSubmit) submitPrimary();
    }}>
      <textarea ref={input} aria-label="描述你的任务" placeholder={selectedChoice && !storageReady ? '请先开启临时聊天或连接主电脑…' : '输入问题直接与所选模型对话，或描述你的任务…'} value={query} maxLength={CHAT_MESSAGE_MAX_BYTES}
        disabled={sending}
        onCompositionStart={() => setComposing(true)}
        onCompositionEnd={() => setComposing(false)}
        onKeyDown={event => {
          if (chatEnterSends({key: event.key, shiftKey: event.shiftKey, altKey: event.altKey, ctrlKey: event.ctrlKey, metaKey: event.metaKey, isComposing: event.nativeEvent.isComposing, keyCode: event.keyCode}, composing)) {
            event.preventDefault();
            if (canSubmit) submitPrimary();
          }
        }}
        onChange={event => setQuery(event.target.value)} rows={activeThread ? 2 : 3}/>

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
        disabled={sending || !!attempt?.unknown || !storageReady}
        compact
      />}

      <div className="av-composer-actions">
        <select aria-label="选择模型或应用" value={selection} onChange={event => selectOption(event.target.value)}
          disabled={sending || !!attempt?.unknown}>
          <option value="">{!modelsLoaded ? '正在读取模型…' : '选择模型或应用（不自动选收费模型）'}</option>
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
          {items.length > 0 && <optgroup label="站内应用">
            {items.map(app => <option key={app.id} value={`app:${app.id}`}>{app.name}</option>)}
          </optgroup>}
        </select>
        <button type="button" className="av-icon" disabled={sending} onClick={() => setModelRevision(v => v + 1)} aria-label="刷新模型列表"><RefreshCw size={15}/></button>
        <Link className="av-chip" href="/dashboard/models">配置个人 Key</Link>
        {!activeThread && <button className="av-button av-recommend" type="button" onClick={() => void recommend()} disabled={busy || sending || !catalog.data || !query.trim()}><Sparkles size={15}/> {busy ? '推荐中…' : '帮我推荐'}</button>}
        <button type="submit" className="av-button av-primary av-send" aria-label={selectedChoice ? '发送消息' : '打开所选应用'}
          disabled={!canSubmit}>{sending ? '发送中…' : <ArrowRight size={19}/>}</button>
      </div>
      <div className="av-composer-foot">
        <span className={chatBytes(query) > CHAT_MESSAGE_MAX_BYTES ? 'av-error' : 'av-composer-hint'}>
          {selectedChoice ? `${chatBytes(query)} / 24,576 字节${context ? ` · 本次外发 ${context.messages.length} 条` : ''}` : '无个人 Key 也可直接选用平台模型'}
        </span>
        <span className="av-composer-hint">Enter 发送 · Shift+Enter 换行</span>
      </div>
    </form>

    {modelsError && <p role="alert" className="av-error">暂时无法读取模型列表，请点击刷新重试。</p>}
    {!activeThread && <>
      <nav className="av-quick-apps" aria-label="快捷入口">
        {quickApps.map(({href, label, tag, icon: Icon}) => <Link key={href} href={href} className="av-quick-app">
          <Icon size={15} aria-hidden="true"/> {label} <small>{tag}</small>
        </Link>)}
      </nav>
      {catalog.pending ? <p className="av-muted" role="status">正在读取应用目录…</p> :
        catalog.error ? <Feedback alert action={catalog.reload}>暂时无法读取应用目录。草稿已保留，仍可直接选择模型对话。</Feedback> :
        !items.length ? <p className="av-muted" role="status">目录暂时没有上架应用，可直接选择模型开始对话。</p> :
        <p className="av-muted"><Cpu size={14} style={{display: 'inline', verticalAlign: '-2px'}} aria-hidden="true"/> 主输入不会自动选择收费模型；确认授权后按 Enter 直接发送。</p>}
    </>}
    {message && <p role="status" className="av-muted">{message} <Link href="/dashboard/market">浏览市场</Link> · <Link href="/dashboard/models">配置个人 Key</Link></p>}
    {candidates.length > 0 && <section className="av-candidates" aria-label="推荐应用">
      {candidates.map(({app_id, reason, prefill}) => <article className="av-card" key={app_id}>
        <h2>{items.find(app => app.id === app_id)?.name}</h2><p>{reason}</p>
        <button className="av-button" onClick={() => open(app_id, recommendedIntent.current, prefill)}>使用预填</button>
      </article>)}
    </section>}
  </div></section>;
}

const freeCpuAppIds = new Set(['copywriter', 'csv-insights', 'knowledge-digest']);

function AppPrice({app}: {app: App}) {
  if (usesGpu(app)) return <span className="av-pill">自有 NVIDIA 设备 · 0 点</span>;
  const workflow = workflowFor(app.id, app.kind);
  if (!workflow) return <span className="av-pill">查看运行条件</span>;
  if (freeCpuAppIds.has(app.id) || app.copy_fee_points === 0) return <span className="av-pill">{workflow.method} · 免费（0 积分）</span>;
  if (app.copy_fee_points === undefined) return <span className="av-pill">查看运行条件</span>;
  return <span className="av-pill">{`${workflow.method} · ${points(app.copy_fee_points)} / 次`}</span>;
}

function MarketPage() {
  const {phase} = useV2Session();
  const catalog = useCatalog();
  const {filter, setFilter, scroll} = useMarketPosition();
  const items = catalog.data?.items;
  const categories = [...new Set(items?.map(categoryOf) ?? [])];
  const search = filter.query.trim().toLocaleLowerCase();
  const visible = items?.filter(app => (filter.category === 'all' || categoryOf(app) === filter.category) &&
    `${app.name} ${app.description} ${app.id}`.toLocaleLowerCase().includes(search)) ?? [];
  const restoring = phase === 'restoring';
  useLayoutEffect(() => {
    if (!items || restoring) return;
    window.scrollTo(0, scroll.current);
    // Detach during the navigation commit, before the shorter page scrolls to zero.
    const remember = () => {scroll.current = window.scrollY;};
    window.addEventListener('scroll', remember, {passive: true});
    return () => window.removeEventListener('scroll', remember);
  }, [items, restoring, scroll]);
  // ActorConsole is keyed by identity. Don't accept edits in a provisional guest tree.
  if (restoring) return <section className="av-page" aria-busy="true">
    <h1>应用市场</h1>
    <Feedback>{items ? '正在恢复会话…' : '正在加载应用…'}</Feedback>
  </section>;
  return <section className="av-page">
    <h1>应用市场</h1>
    <div className="av-market-filter">
      <label>搜索应用<input type="search" value={filter.query} placeholder="输入应用名称或关键词"
        onChange={event => setFilter({...filter, query: event.target.value})}/></label>
      <label>分类<select value={filter.category} onChange={event => setFilter({...filter, category: event.target.value})}>
        <option value="all">全部分类</option>{categories.map(key => <option key={key} value={key}>{categoryName(key)}</option>)}
      </select></label>
    </div>
    {catalog.pending ? <Feedback>正在加载应用…</Feedback> : catalog.error ? <Feedback alert action={catalog.reload}>暂时无法加载应用目录。</Feedback> :
      visible.length === 0 ? <Feedback action={search || filter.category !== 'all' ? () => setFilter({query: '', category: 'all'}) : undefined}
        label="清除筛选">{items?.length ? '没有符合筛选条件的应用。' : '目录暂时没有上架应用。'}</Feedback> :
      <div className="av-market-grid">{visible.map(app => <Link className="av-card av-app-card" key={app.id} href={appPath(app.id)}
        onClick={() => {scroll.current = window.scrollY;}}>
        {usesGpu(app) ? <AudioWaveform size={24}/> : <FileText size={24}/>}
        <h2>{app.name}</h2><p>{app.description}</p>
        <div className="av-app-card-foot">
          <AppPrice app={app}/>
          <span className="av-app-card-cta">打开应用 <ArrowRight size={15} aria-hidden="true"/></span>
        </div>
      </Link>)}</div>}
  </section>;
}

function AppPage({id}: {id: string}) {
  const {data: app, pending, error, reload} = useResource<App>(`/apps/${encodeURIComponent(id)}`);
  const {actor, session, signIn, capabilities} = useV2Session();
  const {drafts, putDraft, records, reportDevices, setGpuReadsDevices} = useConsole();
  const search = useSearchParams();
  const router = useRouter();
  const [selectedView, setView] = useState<'detail' | 'preview' | 'gpu'>();
  const [sample, setSample] = useState(false);
  const view = selectedView ?? (search.get('view') === 'gpu' ? 'gpu' : 'detail');
  const available = capabilities?.owned_gpu_available === true;
  const showGpu = !!app && usesGpu(app) && view === 'gpu' && !!actor && available;
  useEffect(() => {
    if (!showGpu) return;
    setGpuReadsDevices(true);
    return () => setGpuReadsDevices(false);
  }, [showGpu, setGpuReadsDevices]);
  if (!app) return <section className="av-page">
    <Link className="av-back" href="/dashboard/market" scroll={false}><ArrowLeft size={16}/> 应用市场</Link>
    {pending ? <Feedback>正在读取应用…</Feedback> : <Feedback alert={!!error} action={reload}>无法读取此应用，可能已下架。</Feedback>}
  </section>;
  const detail = appDetail(app);
  const workflow = workflowFor(app.id, app.kind);
  const initial = sample || search.has('example') ? {...detail.sample, name: detail.sample.name || app.name} : emptyDraft;
  const draft = drafts[id] ?? initial;
  const setDraft = (value: Draft) => putDraft(id, value);
  if (view === 'preview') return <div className="av-page"><FreePreview app={app} back={() => setView('detail')}
    useSample={() => {setSample(true); if (actor) setDraft(detail.sample); setView('detail');}}/></div>;
  if (showGpu) return <div className="av-page"><OwnGpuWorkspace app={app} initialScript={draft.script} reportDevices={reportDevices}
    records={records} back={() => setView('detail')} nodes={() => router.push('/dashboard/devices')} models={() => router.push('/dashboard/models')}/></div>;
  if (usesGpu(app)) return <div className="av-page"><OwnGpuExperience app={app} available={available} signedIn={!!session}
    back={() => router.push('/dashboard/market', {scroll: false})} preview={() => setView('preview')}
    nodes={() => router.push('/dashboard/devices')} models={() => router.push('/dashboard/models')}
    draft={session ? draft.script : undefined} onDraftChange={actor ? script => setDraft({...draft, script}) : undefined}
    launch={() => {
      if (session) setView('gpu');
      else signIn(() => {
        const params = new URLSearchParams(search.toString());
        params.set('view', 'gpu');
        router.replace(`${appPath(id)}?${params.toString()}`);
      });
    }}/></div>;
  return <section className="av-page">
    <Link className="av-back" href="/dashboard/market" scroll={false}><ArrowLeft size={16}/> 应用市场</Link>
    <header className="av-detail-head"><h1>{app.name}</h1><p>{app.description}</p><AppPrice app={app}/></header>
    {session ? workflow ? <TemplateWorkbench app={app} workflow={workflow} session={session} draft={draft} change={setDraft}/> :
      <Feedback>当前应用暂无可用的网页任务表单。</Feedback> :
      <div className="av-detail-grid"><section className="av-card"><h2>使用方式</h2><p>{detail.material}</p>
        <button className="av-button av-primary" onClick={() => signIn(() => {})}>登录并填写任务 <ArrowRight size={16}/></button></section>
        <aside className="av-card"><h2>运行条件</h2><p>{detail.boundary}</p></aside></div>}
  </section>;
}

function MyApps() {
  const list = useResource<{items: Instance[]}>('/instances');
  const {putDraft} = useConsole();
  return <section className="av-page"><h1>我的应用</h1>
    {list.pending ? <Feedback>正在读取我的应用…</Feedback> : list.error ? <Feedback alert action={list.reload}>无法读取我的应用。</Feedback> :
      list.data?.items.length ? <div className="av-market-grid">{list.data.items.map(instance =>
        <Link key={instance.id} className="av-card av-app-card" href={appPath(instance.app_id)} onClick={() => putDraft(instance.app_id, {...instance.config, name: instance.name})}>
          <Boxes size={23}/><h2>{instance.name}</h2><p>{when(instance.updated_at)}</p></Link>)}</div> :
        <div className="av-card av-feedback"><p>还没有使用过的应用。</p><Link className="av-button" href="/dashboard/market">浏览应用市场</Link></div>}
  </section>;
}

function History() {
  const {recent: first} = useConsole();
  const [pages, setPages] = useState<RecentPage[]>([]);
  const [problem, setProblem] = useState(false);
  const [busy, setBusy] = useState(false);
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);
  const cursor = (pages.at(-1) ?? first.data)?.next_cursor;
  const unique = new Set<string>();
  const rows = [...(first.data?.items ?? []), ...pages.flatMap(page => page.items)].filter(item => {
    const key = item.kind + item.id;
    if (unique.has(key)) return false;
    unique.add(key);
    return true;
  });

  async function more() {
    if (!cursor || pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setProblem(false);
    try {
      const page = await loadRecent(AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]), cursor, first.data?.source);
      if (page.next_cursor && (page.next_cursor === cursor || pages.some(item => item.next_cursor === page.next_cursor))) throw new Error('Repeated cursor');
      if (!controller.signal.aborted) setPages(current => [...current, page]);
    } catch {
      if (!controller.signal.aborted) setProblem(true);
    } finally {
      if (!controller.signal.aborted) {pending.current = null; setBusy(false);}
    }
  }

  return <section className="av-page"><h1>运行记录</h1>
    {first.pending ? <Feedback>正在读取任务…</Feedback> : first.error ? <Feedback alert action={first.reload}>无法读取运行记录。</Feedback> :
      !rows.length ? <Feedback>还没有任务。</Feedback> : <div className="av-card av-list">
        {first.data?.source === 'runs' && <p className="av-muted">数字人会话摘要暂不可用，当前显示普通任务。</p>}
        {rows.map(item => item.kind === 'run' ? <Link key={item.kind + item.id} href={runPath(item.id)}>
          <span>{item.title ?? taskAppName(item.app_id)}</span><span>{recentStatus(item)}</span>
          <time dateTime={item.updated_at}>{when(item.updated_at)}</time><ArrowRight size={16}/>
        </Link> : <details key={item.kind + item.id} id={item.id} className="av-recent-device">
          <summary>{item.title} · {recentStatus(item)} · {releaseStatus(item)}</summary>
          <dl>
            <dt>创建时间</dt><dd>{when(item.created_at)}</dd>
            <dt>启动时间</dt><dd>{item.started_at ? when(item.started_at) : '未记录'}</dd>
            <dt>停止时间</dt><dd>{item.stopped_at ? when(item.stopped_at) : '未记录'}</dd>
            <dt>资源释放</dt><dd>{releaseStatus(item)}{item.release === 'confirmed' && item.released_at ? ' · ' + when(item.released_at) : ''}</dd>
          </dl>
          <p className="av-muted">会话摘要只读，无法复播。</p>
        </details>)}
        {problem && <p role="alert">下一页读取失败。</p>}
        {cursor && <button className="av-button" disabled={busy} onClick={() => void more()}>{busy ? '正在加载…' : problem ? '重试下一页' : '加载更多'}</button>}
      </div>}
  </section>;
}

function RunPageDetail({id}: {id: string}) {
  const {data: run, pending, reload} = useResource<RunDetail>(`/runs/${encodeURIComponent(id)}`);
  const {putDraft} = useConsole();
  const workflow = run && workflowFor(run.app_id);
  const live = run?.app_id === 'livetalking' || run?.app_id === 'digital-human';
  return <section className="av-page">
    <Link className="av-back" href="/dashboard/runs"><ArrowLeft size={16}/> 运行记录</Link>
    <h1>{run ? taskAppName(run.app_id) : '任务详情'}</h1>
    {!run ? pending ? <Feedback>正在读取任务…</Feedback> : <Feedback alert action={reload}>无法读取该任务。</Feedback> :
      <><p className="av-muted">{STATUS_TEXT[run.status] ?? run.status} · {when(run.updated_at)} · 消耗 {points(run.spent_points)}</p>
        <div className="av-detail-grid">
          <section className="av-card"><h2>原始输入</h2>
            {run.config ? <dl className="av-run-input"><dt>{workflow?.product ?? '任务主题'}</dt><dd>{run.config.product || '—'}</dd>
              <dt>{workflow?.script ?? (live ? '播报台词' : '任务正文')}</dt><dd>{run.config.script || '—'}</dd></dl> : <p>此任务未提供原始输入。</p>}
            {run.config && <Link className="av-button" href={appPath(run.app_id)}
              onClick={() => putDraft(run.app_id, {...run.config!, name: ''})}>以此输入新建任务</Link>}
          </section>
          <section className="av-card"><h2>{workflow?.result ?? '任务结果'}</h2>
            {run.result ? <RunOutput result={run.result} runId={run.id}/> : <p>{run.status === 'FAILED' ? '任务失败。' : '暂时没有输出。'}</p>}
          </section>
        </div></>}
  </section>;
}

function LedgerPage() {
  const {session} = useV2Session();
  const ledger = useResource<{items: {run_id: string; type: string; amount_points?: number; at: string}[]}>('/ledger');
  return <section><h1>积分与账单</h1><p>可用积分 {displayPoints(session?.available_points, session?.precision?.available_minor)} · 账户余额 {displayPoints(session?.balance_points, session?.precision?.balance_minor)}</p>
    {ledger.pending ? <Feedback>正在读取账单…</Feedback> : ledger.error ? <Feedback alert action={ledger.reload}>无法读取账单。</Feedback> :
      ledger.data?.items.length ? <div className="av-card av-list">{ledger.data.items.map((entry, index) =>
        <div key={`${entry.at}-${index}`}><span>{({credit: '入账', freeze: '冻结', charge: '扣费', release: '解冻'} as Record<string, string>)[entry.type] ?? entry.type}</span><span>{points(entry.amount_points)}</span><span>{when(entry.at)}</span></div>)}</div> :
        <Feedback>还没有积分记录。</Feedback>}
  </section>;
}

function AccountPage() {
  const {session, signIn} = useV2Session();
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function leave(switchAccount: boolean) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await cookieSession.signOut();
      if (switchAccount) signIn(() => {});
      else router.push('/');
    } catch {
      setError('退出未确认。请检查网络后重试。');
    } finally {setBusy(false);}
  }
  return <section className="av-page"><h1>账户设置</h1><div className="av-card">
    <h2>{session?.display_name}</h2><p>邮箱验证码登录</p><p>可用积分 {displayPoints(session?.available_points, session?.precision?.available_minor)}</p>
    {error && <p className="av-error" role="alert">{error}</p>}
    <div className="av-actions"><button className="av-button" disabled={busy} onClick={() => void leave(false)}>退出登录</button>
      <button className="av-button" disabled={busy} onClick={() => void leave(true)}>切换账号</button></div>
  </div></section>;
}

