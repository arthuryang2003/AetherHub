'use client';

import {ArrowRight} from 'lucide-react';
import Link from 'next/link';
import {useEffect, useRef, useState} from 'react';
import {api, ApiError, body, cookieSession, displayPoints, isFinal, points, STATUS_TEXT, type App, type Instance, type Run, type Session} from './api-client';
import {RunOutput} from './run-display';
import {useConsole} from './v2-console';
import type {RunDetail} from './v2-data';
import {prepareWorkflow, type Workflow} from './v2-workflow-policy';
import type {Draft} from './workbench';

export const emptyDraft = {name: '', product: '', script: ''};

const FREE_CPU_APPS = new Set(['copywriter', 'csv-insights', 'knowledge-digest']);

export function TemplateWorkbench({app, workflow, draft, change, session}: {
  app: App; workflow: Workflow; draft: Draft; change: (draft: Draft) => void; session: Session;
}) {
  const {attempts, putAttempt, operations, changedRuns} = useConsole();
  const attempt = attempts[app.id];
  const [confirm, setConfirm] = useState(false);
  const [checkedInputs, setCheckedInputs] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const fee = FREE_CPU_APPS.has(app.id) ? 0 : app.copy_fee_points;
  const freeApp = fee === 0;
  const budget = freeApp ? 0 : Math.max(fee ?? 0, app.minimum_budget_points ?? 0);
  const enough = freeApp || (fee !== undefined && budget > 0 && (session.available_points ?? 0) >= budget);
  const {instance: payload, errors} = prepareWorkflow(app, workflow, draft);
  const invalid = Object.keys(errors).length > 0;
  const activeRun = attempt?.run;
  const activeRunId = activeRun?.id;
  const polling = !!activeRun && !isFinal(activeRun);
  const [pollError, setPollError] = useState(false);
  useEffect(() => {
    if (!activeRunId || !polling) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const run = await api<Run>(`/runs/${encodeURIComponent(activeRunId)}`, {signal: AbortSignal.any([controller.signal, AbortSignal.timeout(10000)])});
        if (controller.signal.aborted || run.id !== activeRunId) return;
        setPollError(false);
        putAttempt(app.id, {pending: false, run});
        if (isFinal(run)) {changedRuns(); return;}
      } catch (error) {
        if (controller.signal.aborted) return;
        setPollError(true);
        if (error instanceof ApiError && [401, 403, 404].includes(error.status)) return;
      }
      timer = setTimeout(() => void poll(), 2500);
    };
    timer = setTimeout(() => void poll(), 1200);
    return () => {controller.abort(); clearTimeout(timer);};
  // Polling belongs to the currently visible run.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRunId, polling, app.id]);

  useEffect(() => {
    const element = dialog.current;
    if (confirm) {
      if (!element?.open) element?.showModal();
    } else if (element?.open) {element.close(); trigger.current?.focus();}
  }, [confirm]);

  async function start() {
    if (!enough || invalid || operations.current.has(app.id) || attempt?.uncertain || polling) return;
    const actor = cookieSession.actor();
    if (!actor) return;
    const controller = new AbortController();
    operations.current.set(app.id, controller);
    const signal = () => AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    const current = () => !controller.signal.aborted && cookieSession.actor() === actor;
    let submission: {instanceId: string; key: string} | undefined;
    setConfirm(false);
    setPollError(false);
    putAttempt(app.id, {pending: true});
    try {
      const checked = await cookieSession.check();
      if (!current()) return;
      if (!checked) throw new Error('Unable to confirm account');
      const instance = await api<Instance>('/instances', {
        ...body(payload), signal: signal(),
      });
      if (!current()) return;
      if (!instance.id) throw new Error('Invalid instance response');
      const key = crypto.randomUUID();
      submission = {instanceId: instance.id, key};
      const run = await api<Run>('/runs', {
        ...body({instance_id: instance.id, mode: 'copy', budget_points: budget, permissions: []}), signal: signal(),
        headers: {'Idempotency-Key': key},
      });
      if (!run.id || run.instance_id !== instance.id) throw new Error('Invalid run receipt');
      if (current()) {putAttempt(app.id, {pending: false, run}); changedRuns();}
    } catch (error) {
      if (!current()) return;
      const uncertain = !!submission && (!(error instanceof ApiError) || error.status === 0 || error.status >= 500 || error.status >= 200 && error.status < 300);
      putAttempt(app.id, {pending: false, submission: uncertain ? submission : undefined, uncertain,
        message: uncertain ? '提交结果待确认。可以查询本次任务。' :
          error instanceof ApiError && error.code === 'invalid_instance' ? '任务名称或内容超出限制，请检查上方字段。' :
          error instanceof ApiError && error.code === 'invalid_workflow_input' ? '任务输入未通过运行校验，请核对必填字段和长度。' :
          !submission ? '未能准备任务，运行请求尚未发出。' :
          error instanceof ApiError && error.code === 'insufficient_balance' ? '可用积分不足。' : '运行请求被拒绝，请查看积分和任务条件。'});
    } finally {operations.current.delete(app.id);}
  }

  async function recover() {
    const submission = attempt?.submission;
    if (!submission || operations.current.has(app.id)) return;
    const controller = new AbortController();
    operations.current.set(app.id, controller);
    const actor = cookieSession.actor();
    const current = () => !controller.signal.aborted && cookieSession.actor() === actor;
    putAttempt(app.id, {...attempt, pending: true});
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
      const run = await api<RunDetail>('/runs/by-idempotency-key', {
        signal, headers: {'Idempotency-Key': submission.key},
      });
      if (!run.id || run.instance_id !== submission.instanceId || run.app_id !== app.id) throw new Error('Invalid run receipt');
      if (current()) {putAttempt(app.id, {pending: false, run}); changedRuns();}
    } catch (error) {
      if (current()) putAttempt(app.id, {pending: false, uncertain: true, submission,
        message: error instanceof ApiError && error.status === 404 ?
          '暂未找到本次任务，可以稍后再查询。' : '查询失败，稍后可以再次核对。'});
    } finally {operations.current.delete(app.id);}
  }

  const sourceHelp = workflow.hint;
  const productError = draft.product || checkedInputs ? errors.product : undefined;
  const scriptError = draft.script || checkedInputs ? errors.script : undefined;
  return <div className="av-detail-grid">
    <section className="av-card"><h2>{workflow.heading}</h2>
      <form className="av-fields" noValidate onSubmit={event => {
        event.preventDefault();
        setCheckedInputs(true);
        if (invalid) {
          const field = event.currentTarget.elements.namedItem(Object.keys(errors)[0]);
          if (field instanceof HTMLElement) field.focus();
        } else if (enough && !attempt?.pending && !attempt?.uncertain && !polling) setConfirm(true);
      }}>
        <label>任务名称<input name="name" value={draft.name} placeholder={app.name} aria-invalid={!!errors.name || undefined}
          aria-describedby={errors.name ? 'av-task-name-error' : undefined} onChange={event => change({...draft, name: event.target.value})}/></label>
        {errors.name && <p className="av-error" id="av-task-name-error" role="status">{errors.name}</p>}
        <label>{workflow.product}<textarea name="product" required value={draft.product} rows={3} aria-invalid={!!productError || undefined}
          aria-describedby={productError ? 'av-task-product-error' : undefined} onChange={event => change({...draft, product: event.target.value})}/></label>
        {productError && <p className="av-error" id="av-task-product-error" role="status">{productError}</p>}
        <label>{workflow.script}{workflow.sourceRequired ? '（必填）' : '（可选）'}<textarea name="script" required={workflow.sourceRequired}
          value={draft.script} rows={workflow.sourceRequired ? 9 : 3} wrap={workflow.sourceRequired ? 'off' : undefined}
          aria-invalid={!!scriptError || undefined} aria-describedby={[sourceHelp && 'av-task-source-help', scriptError && 'av-task-source-error'].filter(Boolean).join(' ') || undefined}
          onChange={event => change({...draft, script: event.target.value})}/></label>
        {sourceHelp && <p id="av-task-source-help" className="av-muted">{sourceHelp}</p>}
        {scriptError && <p className="av-error" id="av-task-source-error" role="status">{scriptError}</p>}
        <button ref={trigger} className="av-button av-primary" disabled={!enough || polling || !!attempt?.pending || !!attempt?.uncertain}>
          {attempt?.pending ? '正在处理…' : freeApp ? `确认${workflow.action}` : '查看费用并确认'} <ArrowRight size={16}/>
        </button>
      </form>
      {attempt?.message && <p className="av-error" role="alert">{attempt.message}</p>}
      {attempt?.uncertain && <button className="av-button" disabled={attempt.pending} onClick={() => void recover()}>查询本次任务</button>}
    </section>
    <aside className="av-card"><h2>任务方式与费用</h2>
      <p>{workflow.method} · {freeApp ? '免费执行，不扣除平台积分。' : `成功后扣 ${points(fee)}，失败不扣积分。`}</p>
      <p>可用积分 {displayPoints(session.available_points, session.precision?.available_minor)}</p>
      {!enough && <p className="av-muted">{fee === undefined ? '暂时无法确认目录费用。' : '可用积分未达到本次预算。'}</p>}
      {activeRun && <div className="av-outcome">
        <p role="status">{STATUS_TEXT[activeRun.status] ?? activeRun.status}</p>
        {pollError && polling && <p role="status">暂时无法刷新任务状态，可在运行记录中核对。</p>}
        {activeRun.result && <><h3>{workflow.result}</h3><RunOutput result={activeRun.result} runId={activeRun.id}/></>}
        {activeRun.status === 'FAILED' && <p role="alert">{workflow.sourceRequired ? '任务失败。请核对来源和格式后重新确认。' : '生成失败。可编辑输入后重新确认。'}</p>}
        <Link href={`/dashboard/runs/${encodeURIComponent(activeRun.id)}`}>查看运行记录</Link>
      </div>}
    </aside>
    <dialog ref={dialog} className="av-dialog" aria-labelledby="av-template-confirm-title" onCancel={event => {event.preventDefault(); setConfirm(false);}}>
      <h2 id="av-template-confirm-title">确认{workflow.action}</h2>
      <p>{workflow.method}。{freeApp ? '本次免费执行，不冻结也不扣除积分。' : `本次最多冻结 ${points(budget)}，成功扣 ${points(fee)}，失败不扣积分。`}</p>
      <div className="av-actions"><button type="button" className="av-button" onClick={() => setConfirm(false)}>返回修改</button>
        <button type="button" className="av-button av-primary" onClick={() => void start()}>{workflow.sourceRequired ? `确认${workflow.action}` : '确认生成'}</button></div>
    </dialog>
  </div>;
}
