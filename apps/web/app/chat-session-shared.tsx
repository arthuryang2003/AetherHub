'use client';

import {ShieldCheck} from 'lucide-react';
import {useEffect, useState} from 'react';
import {ApiError, minorPoints} from './api-client';
import type {ConversationTarget, Pending} from './chat-archive';
import {isUnknownInference, type ModelBilling, type ModelDispatchView, type ModelInferenceTurn, type ModelUsage} from './model-service-client';
import {formatMinorRate, minimumPlatformChargeMinor, MODEL_MAX_DAILY_BUDGET_MINOR, recommendedPlatformChargeMinor} from './model-service-policy';
import type {Assistant, ChatModelChoice} from './v2-chat-policy';

export type ChatAttempt = {
  id: string;
  unknown: boolean;
  usage?: ModelUsage;
  billing?: ModelBilling;
  status?: ModelDispatchView['status'];
};

export type LocalTurn = {
  target: ConversationTarget | null;
  turns: ModelInferenceTurn[];
};

export type UnwritableTurnGroup = {
  afterSavedCount: number;
  turnNumber: number;
  turns: ModelInferenceTurn[];
  reason: string;
};

export type CachedAuthorization = {
  bindingKey: string;
  id: string;
  expiresAt: number;
  maxChargeMinor: number;
  priceVersion?: number;
};

export type ChatDraft = {
  assistant?: Assistant;
  prompt: string;
  temporary: boolean;
  local?: LocalTurn;
  unwritable?: UnwritableTurnGroup[];
  attempt?: ChatAttempt;
  pending?: Pending;
  selected?: string;
  modelKey?: string;
  tempConvId?: string;
  authorization?: CachedAuthorization | null;
  budgetMinor?: number;
};

export const billingStatusLabels: Record<ModelBilling['status'], string> = {
  pending: '已受理，等待结算',
  settled: '已按实际 Token 结算',
  pending_review: '供应商结果待核实（已暂冻，不自动重发）',
  released: '未产生有效用量，暂冻已释放',
};

export function mergeDisplayTurns(
  savedHistory: readonly ModelInferenceTurn[],
  unwritable: readonly UnwritableTurnGroup[],
  shownLocal: readonly ModelInferenceTurn[],
): Array<{turn: ModelInferenceTurn; status: 'saved' | 'unwritable' | 'local'; reason?: string}> {
  const result: Array<{turn: ModelInferenceTurn; status: 'saved' | 'unwritable' | 'local'; reason?: string}> = [];
  const byAnchor = new Map<number, UnwritableTurnGroup[]>();
  for (const group of unwritable) {
    const anchor = Math.min(group.afterSavedCount, savedHistory.length);
    const list = byAnchor.get(anchor) ?? [];
    list.push(group);
    byAnchor.set(anchor, list);
  }
  const emitAnchor = (index: number) => {
    const groups = byAnchor.get(index);
    if (!groups) return;
    for (const group of groups) {
      for (const turn of group.turns) result.push({turn, status: 'unwritable', reason: group.reason});
    }
  };
  emitAnchor(0);
  for (let i = 0; i < savedHistory.length; i++) {
    result.push({turn: savedHistory[i], status: 'saved'});
    emitAnchor(i + 1);
  }
  for (const turn of shownLocal) {
    result.push({turn, status: 'local'});
  }
  return result;
}

export function unsavedRangeSummary(
  unwritable: readonly UnwritableTurnGroup[],
  pending: Pending | undefined,
  localCount: number,
  temporary: boolean,
): string {
  const parts: string[] = [];
  if (unwritable.length > 0) {
    const labels = unwritable.map(g => `第 ${g.turnNumber} 轮（${g.reason}）`).join('、');
    parts.push(`以下轮次未被主电脑保存：${labels}，完整内容仅留在本页，后续较短轮次仍可正常保存。`);
  }
  if (pending?.kind === 'save') {
    const unsaved = pending.turns.length - pending.saved;
    if (unsaved > 0) {
      parts.push(`当前有 ${unsaved} 条待落盘消息（已落盘 ${pending.saved} 条），内容保留在本页。`);
    }
  } else if (temporary && localCount > 0) {
    parts.push(`临时聊天模式，当前 ${localCount} 条消息仅留在本页。`);
  }
  return parts.join(' ');
}

export type ClassifiedInferenceError = {
  clearAuth?: boolean;
  unknownAttempt?: boolean;
  budgetTooLow?: boolean;
  notice: string;
};

export function classifyInferenceError(error: unknown, id?: string): ClassifiedInferenceError {
  if (error instanceof ApiError) {
    if (error.code === 'model_authorization_required') {
      return {
        clearAuth: true,
        notice: '当前会话的模型授权已失效或不匹配，请重新勾选确认后再发送。草稿已保留。',
      };
    }
    if (error.code === 'model_revision_conflict' || error.code === 'model_price_version_conflict') {
      return {
        clearAuth: true,
        notice: error.code === 'model_price_version_conflict'
          ? '平台模型价格版本已更新。请刷新模型列表核对最新单价后再确认。草稿已保留。'
          : '模型配置版本已变化。请刷新模型列表后重新选择。草稿已保留。',
      };
    }
    if (error.code === 'model_budget_too_low') {
      return {
        clearAuth: true,
        budgetTooLow: true,
        notice: '当前授权的单次预算上限不足以覆盖本轮上下文，请求未外发。请调高单次预算上限并重新勾选确认，或开始新对话缩短上下文。草稿已保留。',
      };
    }
    if (error.code === 'insufficient_balance') {
      return {
        notice: '可用积分余额不足以覆盖本次平台模型预留预算，请求未外发。可补充积分、降低单次预算上限或改用个人 API Key 模型（0 积分）。草稿已保留。',
      };
    }
    if (error.code === 'model_quota_exceeded') {
      return {
        notice: '已达到该平台模型的每日调用或预算上限，请求未外发。草稿已保留。',
      };
    }
    if (error.status === 502 && error.code === 'model_connection_failed') {
      return {
        notice: '供应商在执行前拒绝了本次请求，暂冻积分已释放（未扣费）。草稿已保留。',
      };
    }
    if (id && error.status === 409 && (error.code === 'idempotency_conflict' || error.code === 'model_dispatch_used')) {
      return {
        unknownAttempt: true,
        notice: '请求编号与既有提交冲突。请点击「只读核对回执」核查原编号的用量与结算状态（回执不含正文），系统不会自动重发。草稿已保留。',
      };
    }
  }
  if (id && isUnknownInference(error)) {
    return {
      unknownAttempt: true,
      notice: '供应商结果未确认，可能已受理或暂冻积分。请点击「只读核对回执」（仅含用量与结算，不返回正文），系统不会自动重发。草稿已保留。',
    };
  }
  return {
    notice: '本次请求被拒绝。已保留草稿，请核对模型设置、余额或供应商限额。',
  };
}

export function PlatformBudgetBar({
  choice,
  messages,
  budgetMinor,
  onBudgetChange,
  validAuth,
  consent,
  onConsentChange,
  disabled,
  compact = false,
}: {
  choice: ChatModelChoice;
  messages: readonly ModelInferenceTurn[];
  budgetMinor: number;
  onBudgetChange: (minor: number) => void;
  validAuth: CachedAuthorization | null;
  consent: boolean;
  onConsentChange: (checked: boolean) => void;
  disabled: boolean;
  compact?: boolean;
}) {
  const [editingBudget, setEditingBudget] = useState(false);
  const [draftPoints, setDraftPoints] = useState(() => (budgetMinor / 100).toFixed(2));

  useEffect(() => {
    setDraftPoints((budgetMinor / 100).toFixed(2));
  }, [budgetMinor]);

  if (choice.scope === 'personal') {
    if (validAuth) {
      return <div className={compact ? 'av-direct-auth-bar' : 'av-chat-auth-bar'} role="status">
        <ShieldCheck size={14} aria-hidden="true"/>
        <span>已确认个人模型（{choice.serviceName} · 平台 0 积分），本会话可直接发送</span>
      </div>;
    }
    return <label className={compact ? 'av-direct-consent-bar' : 'av-chat-consent-bar'}>
      <input type="checkbox" checked={consent} disabled={disabled}
        onChange={event => onConsentChange(event.target.checked)}/>
      <span>确认将上下文发往个人模型「{choice.modelName}」（{choice.serviceName} · 平台 0 积分）</span>
    </label>;
  }

  const dailyCap = choice.quota?.daily_budget_minor && choice.quota.daily_budget_minor > 0
    ? choice.quota.daily_budget_minor
    : MODEL_MAX_DAILY_BUDGET_MINOR;
  const requiredMinor = messages.length ? minimumPlatformChargeMinor(choice.pricing, messages) : 1;
  const suggestedMinor = recommendedPlatformChargeMinor(choice.pricing, messages, choice.quota);
  const exceedsDailyCap = requiredMinor > dailyCap;
  const budgetTooLow = budgetMinor < requiredMinor;
  const authCoversContext = !!validAuth && validAuth.maxChargeMinor >= requiredMinor;

  const commitBudget = (rawValue: string) => {
    const parsed = Number.parseFloat(rawValue);
    if (!Number.isFinite(parsed) || parsed <= 0) return;
    const minor = Math.min(dailyCap, Math.max(1, Math.round(parsed * 100)));
    if (minor !== budgetMinor) {
      onBudgetChange(minor);
      onConsentChange(false);
    }
  };

  return <div className="av-budget-box">
    {authCoversContext && !editingBudget ? <div className={compact ? 'av-direct-auth-bar' : 'av-chat-auth-bar'} role="status">
      <ShieldCheck size={14} aria-hidden="true"/>
      <span>已授权平台模型（价格 v{choice.pricing.price_version} · 单次上限 {minorPoints(validAuth.maxChargeMinor)}），本会话续聊无需重复勾选</span>
      <button type="button" className="av-budget-edit-btn" disabled={disabled} onClick={() => setEditingBudget(true)}>调整上限</button>
    </div> : <>
      <div className="av-budget-row">
        <label className="av-budget-field">
          <span>单次预算上限（积分）</span>
          <input
            type="number"
            aria-label="单次预算上限（积分）"
            min="0.01"
            max={(dailyCap / 100).toFixed(2)}
            step="0.01"
            value={draftPoints}
            disabled={disabled}
            onChange={event => {
              setDraftPoints(event.target.value);
              commitBudget(event.target.value);
            }}
          />
        </label>
        <span className="av-budget-meta">
          本轮上下文最低预留 {minorPoints(requiredMinor)} · 建议 {minorPoints(suggestedMinor)}
          {choice.quota?.daily_budget_minor ? ` · 日额度 ${minorPoints(choice.quota.daily_budget_minor)}` : ''}
        </span>
        {budgetTooLow && !exceedsDailyCap && <button type="button" className="av-chip-btn av-chip-accent" disabled={disabled}
          onClick={() => {
            onBudgetChange(suggestedMinor);
            onConsentChange(false);
            setEditingBudget(false);
          }}>填入建议上限（{minorPoints(suggestedMinor)}）</button>}
        {authCoversContext && editingBudget && <button type="button" className="av-chip-btn" onClick={() => setEditingBudget(false)}>完成</button>}
      </div>
      {budgetTooLow && <p role="alert" className="av-error av-chat-mini">
        {exceedsDailyCap
          ? `本轮上下文最低预留（${minorPoints(requiredMinor)}）已超过该模型日预算上限（${minorPoints(dailyCap)}），请开始新对话缩短上下文。`
          : `本轮上下文至少需要 ${minorPoints(requiredMinor)} 预留预算，高于当前上限 ${minorPoints(budgetMinor)}。不会自动提价，请主动调高上限并重新勾选确认。`}
      </p>}
      <label className={compact ? 'av-direct-consent-bar' : 'av-chat-consent-bar'}>
        <input type="checkbox" checked={consent} disabled={disabled}
          onChange={event => onConsentChange(event.target.checked)}/>
        <span>确认使用平台模型「{choice.name}」（价格 v{choice.pricing.price_version} · 输入 {formatMinorRate(choice.pricing.input_minor_per_1k)} / 输出 {formatMinorRate(choice.pricing.output_minor_per_1k)} · 单次预留上限 {minorPoints(budgetMinor)}）</span>
      </label>
    </>}
  </div>;
}
