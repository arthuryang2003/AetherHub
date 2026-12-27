import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { lstat, mkdir, readdir, readFile, realpath, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { authStart, authVerify, issueInvite, operatorLogin } from './api.mjs';
import { launch } from './chromium.mjs';
import {
  approvedMarker, check, cookieName, eventually, expect, mailbox, mailCode,
  outputDirectory, safeFailure, sessionFields, sleep, syntheticAddress,
} from './common.mjs';
import { assertNoArchiveWrites, assertUnknownOutcome, clickText, parseNodeTaskLog, verifyLocalCpuSummaryTask } from './path-b-browser.mjs';
import { checkPrivacyEnvironment, modelEnvironment } from './path-b-profile.mjs';

const syntheticKey = 'aetherhub-synthetic-model-fixture-v1';
const inferencePath = '/api/model-inference';
const chatModelSelect = '.av-chat-model-row select';
const chatComposer = '#av-chat-prompt';
const chatConsent = '.av-chat-consent-bar input';
const chatAuthBar = '.av-chat-auth-bar';
const chatSubmit = '.av-chat-composer-dock button[type=submit]';
const chatMessages = '.av-chat-messages > li';
const dashModelSelect = '.av-composer-actions select';
const dashComposer = '.av-composer textarea';
const dashConsent = '.av-direct-consent-bar input';
const dashAuthBar = '.av-direct-auth-bar';
const dashSubmit = '.av-composer button.av-send[type=submit]';
const dashMessages = '.av-direct-messages > li';
const budgetInput = '.av-budget-field input[type="number"]';
const topWallet = '.av-top a[href="/dashboard/wallet"]';
const q = JSON.stringify;

const visible = (selector, content) =>
  '[...document.querySelectorAll(' + q(selector) + ')].some(e => e.getClientRects().length && e.innerText.includes(' + q(content) + '))';

const response = (page, offset, path, status, label, timeout = 35000) =>
  eventually(
    () => page.events.slice(offset).find(
      event => event.status === status && (typeof path === 'string' ? event.pathname === path : path.test(event.pathname)),
    ),
    label,
    timeout,
  );

const wait = (page, expression, label, timeout = 20000) =>
  eventually(() => page.evaluate(expression), label, timeout);

function requestCount(page, path, method, offset = 0) {
  return page.events.slice(offset).filter(e => e.pathname === path && e.method === method).length;
}

async function fill(page, selector, value) {
  await page.click(selector);
  await page.key('a', 2);
  await page.text(value);
  await wait(page, 'document.querySelector(' + q(selector) + ')?.value === ' + q(value), 'field accepted input');
}

async function select(page, selector, value) {
  await wait(
    page,
    '(() => { const e = document.querySelector(' + q(selector) + '); '
      + 'if (!e || e.disabled || ![...e.options].some(o => o.value === ' + q(value) + ' && !o.disabled)) return false; '
      + 'e.value = ' + q(value) + '; e.dispatchEvent(new Event("change", {bubbles:true})); return true; })()',
    'select control accepts expected option',
  );
  await wait(page, 'document.querySelector(' + q(selector) + ')?.value === ' + q(value), 'select value updated');
}

function signed(env, cookieValue) {
  return (method, path, body, headers = {}) =>
    env.call(method, path, { body, headers: { ...headers, Cookie: cookieName + '=' + cookieValue } });
}

async function browserInvitedLogin(env, page, role, invite) {
  await page.front();
  await page.goto('/dashboard/models');
  const oldMail = new Set((await mailbox(env, role)).map(item => item.ID));
  check(oldMail.size === 0, 'fresh synthetic inbox required for invited registration');
  check(!(await page.sessionCookies()).some(c => c.name === cookieName), 'context already signed in');
  await clickText(page, '邮箱登录', 'main button');
  await fill(page, '#av-email', syntheticAddress(env, role));
  for (let attempt = 0; ; attempt++) {
    const offset = page.events.length;
    await page.click('dialog[open] form button.av-primary');
    const start = await eventually(
      () => page.events.slice(offset).find(e => e.pathname === authStart && e.status),
      'email start response',
      35000,
    );
    if (start.status === 202) break;
    check(
      attempt < 2 && start.status === 429 && Number.isInteger(start.retryAfter) && start.retryAfter >= 1 && start.retryAfter <= 650,
      'email start failed or unexpected throttle',
    );
    console.log('WAIT email rate limit (' + start.retryAfter + 's)');
    await sleep(start.retryAfter * 1000 + 500);
  }
  const { code } = await mailCode(env, role, oldMail);
  await fill(page, '#av-code', code);
  const offset = page.events.length;
  await page.click('dialog[open] form button.av-primary');
  await response(page, offset, authVerify, 400, 'new email requires invite');
  await fill(page, '#av-invite', invite);
  await page.click('dialog[open] form button.av-primary');
  await response(page, offset, authVerify, 200, 'invited registration verified');
  await wait(page, '!document.querySelector("dialog[open] #email-title")', 'login dialog closed');
  const cookies = (await page.sessionCookies()).filter(c => c.name === cookieName);
  const [cookie] = cookies;
  check(
    cookies.length === 1 && cookie.domain === '127.0.0.3' && cookie.secure && cookie.httpOnly &&
    cookie.sameSite === 'Lax' && cookie.path === '/' && cookie.expires > Date.now() / 1000 &&
    await page.evaluate('!document.cookie.includes(' + q(cookieName) + ')'),
    'session cookie policy violated',
  );
  const call = signed(env, cookie.value);
  const session = expect(await call('GET', '/api/session'), 200, 'signed-in browser session');
  sessionFields(session, 30);
  return { tenant: session.tenant_id, call };
}

async function configurePersonalModelUI(page, { name, providerKind, modelId }) {
  await page.front();
  await page.goto('/dashboard/models');
  await clickText(page, '新增', '.model-list button');
  await fill(page, '.model-form label input:not([type])', name);
  await select(page, '.model-form select', providerKind);
  check(await page.evaluate('!document.querySelector(".model-form input[type=url]")'), 'preset provider exposes custom url');
  await fill(page, '.model-form input[type=password]', syntheticKey);
  let offset = page.events.length;
  await clickText(page, '保存服务配置');
  await response(page, offset, '/api/model-services', 201, 'personal service created');
  await clickText(page, '检查连接');
  offset = page.events.length;
  await clickText(page, '确认检查连接');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/connection$/, 200, 'personal service connection probe');
  await clickText(page, '读取上游目录');
  offset = page.events.length;
  await clickText(page, '确认读取目录');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/models\/refresh$/, 200, 'personal model discovery');
  await wait(
    page,
    '(() => { const models = [...document.querySelectorAll(".model-discovery li code")].map(e => e.innerText); return JSON.stringify(models) === ' + q(q([modelId])) + '; })()',
    'discovery lists exact native fixture model',
  );
  await clickText(page, '添加模型');
  await fill(page, 'form.model-inline-form label:first-child input[required]', modelId);
  await fill(page, 'form.model-inline-form label:nth-child(2) input[required]', modelId);
  offset = page.events.length;
  await clickText(page, '保存模型');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/models$/, 201, 'personal model added');
}

async function setupPlatformModel(operator, { name, providerKind, modelId }) {
  const prefix = '/api/platform/model-services';
  const existing = expect(await operator.call('GET', prefix), 200, 'list platform services');
  const foundSvc = (existing.items ?? []).find(s => s.provider_kind === providerKind && s.enabled);
  if (foundSvc) {
    const foundModel = (foundSvc.models ?? []).find(m => m.model === modelId && m.enabled && m.pricing?.price_version >= 1);
    if (foundModel) return { serviceId: foundSvc.id, modelId: foundModel.id, revision: foundSvc.revision };
  }
  const created = expect(await operator.call('POST', prefix, {
    name,
    provider_kind: providerKind,
    api_key: syntheticKey,
  }), 201, 'platform service created for ' + providerKind);
  const probe = expect(await operator.call('POST', `${prefix}/${created.id}/connection`, {
    revision: created.revision,
    consent: true,
  }), 200, 'platform service connection probe for ' + providerKind);
  check(Array.isArray(probe.models) && probe.models.length === 1 && probe.models[0] === modelId,
    'unexpected platform probe models for ' + providerKind);
  const withModel = expect(await operator.call('POST', `${prefix}/${created.id}/models`, {
    revision: created.revision,
    name: `平台 ${modelId}`,
    model: modelId,
  }), 201, 'platform model added for ' + providerKind);
  const entry = withModel.models[0];
  const priced = expect(await operator.call('PUT', `${prefix}/${created.id}/models/${entry.id}/pricing`, {
    revision: withModel.revision,
    input_minor_per_1k: 100,
    output_minor_per_1k: 300,
    daily_request_limit: 20,
    daily_budget_minor: 2500,
  }), 200, 'platform pricing configured for ' + providerKind);
  check(priced.pricing?.price_version === 1, 'platform pricing version must start at 1');
  return { serviceId: created.id, modelId: entry.id, revision: priced.revision };
}

async function readWallet(account) {
  const w = expect(await account.call('GET', '/api/wallet'), 200, 'read wallet');
  const p = w?.precision;
  check(
    p && p.unit === 'point_minor' && p.scale === 100 &&
    Number.isSafeInteger(p.balance_minor) && Number.isSafeInteger(p.available_minor) && Number.isSafeInteger(p.held_minor),
    'wallet must expose precision point_minor integers',
  );
  return p;
}

async function pickModelOption(page, selectSelector, prefix, labelIncludes) {
  const value = await wait(
    page,
    `(() => {
      const e = document.querySelector(${q(selectSelector)});
      if (!e || e.disabled) return null;
      const opt = [...e.options].find(o => o.value.startsWith(${q(prefix)}) && o.innerText.includes(${q(labelIncludes)}));
      return opt ? opt.value : null;
    })()`,
    'model option available: ' + prefix + ' / ' + labelIncludes,
  );
  await select(page, selectSelector, value);
  return value;
}

async function sendUiTurn(page, {
  composerSelector,
  consentSelector,
  authBarSelector,
  submitSelector,
  messagesSelector,
  prompt,
  budgetPoints,
  expectAuthCached = false,
  expectedStatus = 200,
}) {
  const beforeCount = await page.evaluate(`document.querySelectorAll(${q(messagesSelector)}).length`);
  await fill(page, composerSelector, prompt);
  if (budgetPoints !== undefined) {
    const hasBudget = await page.evaluate(`!!document.querySelector(${q(budgetInput)})`);
    if (hasBudget) {
      await fill(page, budgetInput, budgetPoints);
    }
  }
  const hasConsent = await page.evaluate(`!!document.querySelector(${q(consentSelector)})`);
  if (expectAuthCached) {
    check(!hasConsent && await page.evaluate(`!!document.querySelector(${q(authBarSelector)})`),
      'expected cached session authorization bar without re-checkbox');
  } else if (hasConsent) {
    check(await page.evaluate(`document.querySelector(${q(submitSelector)})?.disabled === true`),
      'submit enabled before explicit consent checkbox');
    await page.click(consentSelector);
  } else {
    check(await page.evaluate(`!!document.querySelector(${q(authBarSelector)})`),
      'missing consent checkbox and authorization bar');
  }
  const offset = page.events.length;
  await page.click(submitSelector);
  await response(page, offset, inferencePath, expectedStatus, 'inference response ' + expectedStatus, 45000);
  check(requestCount(page, inferencePath, 'POST', offset) === 1, 'exactly one inference POST per turn');
  assertNoArchiveWrites(page, offset);
  if (expectedStatus === 200) {
    await wait(
      page,
      `document.querySelectorAll(${q(messagesSelector)}).length === ${beforeCount + 2}`,
      'rendered turn appended to transcript',
      35000,
    );
    const lastReply = await page.evaluate(`(() => {
      const items = [...document.querySelectorAll(${q(messagesSelector)})];
      const last = items[items.length - 1];
      const body = last?.querySelector('.chat-content, :scope > p');
      return (body ? body.innerText : last?.innerText || '').trim();
    })()`);
    check(typeof lastReply === 'string', 'could not read rendered assistant reply from DOM');
    const utf8Bytes = Buffer.byteLength(lastReply, 'utf8');
    return { offset, lastReply, utf8Bytes };
  }
  return { offset };
}

async function verifyWalletBalance(page, account, expectedMinor, expectedDisplay) {
  const w = await readWallet(account);
  check(
    w.balance_minor === expectedMinor && w.available_minor === expectedMinor && w.held_minor === 0,
    `wallet mismatch: expected ${expectedMinor} minor (held 0), got balance=${w.balance_minor}, avail=${w.available_minor}, held=${w.held_minor}`,
  );
  if (expectedDisplay) {
    await wait(page, visible(topWallet, expectedDisplay), 'topbar wallet reflects ' + expectedDisplay, 20000);
  }
  return w;
}

async function runIsolatedNativeCpuNode(env, contextA, accountA, accountB, nodeExe) {
  const resolved = resolve(nodeExe);
  const stat = await lstat(resolved).catch(() => null);
  check(stat?.isFile() && !stat.isSymbolicLink() && stat.size > 0, 'native node executable missing or symlink');
  const real = await realpath(resolved);
  check(real.toLowerCase() === resolved.toLowerCase(), 'native node executable redirected');
  const nodeSha256 = createHash('sha256').update(await readFile(resolved)).digest('hex');

  // Strictly keep credential & runner lock inside apps/node/.aether/v2-browser-node/ (zero writes to C:\Users\...\AppData\Local).
  const isolatedLocalAppData = resolve(resolved, '..', 'localappdata-' + env.marker);
  await mkdir(isolatedLocalAppData, { recursive: true });
  const nodeEnv = {
    ...process.env,
    LOCALAPPDATA: isolatedLocalAppData,
  };

  let activeChild = null;
  const activeLogs = [];
  const stopActive = async () => {
    if (!activeChild) return null;
    const child = activeChild;
    const pid = child.pid;
    activeChild = null;
    if (child.exitCode === null) {
      child.kill();
      await Promise.race([new Promise(r => child.once('exit', r)), sleep(8000)]);
    }
    return pid;
  };
  const startNode = args => {
    const child = spawn(resolved, args, {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: nodeEnv,
      windowsHide: true,
    });
    const logs = [];
    const onChunk = chunk => {
      for (const line of chunk.toString('utf8').split(/\r?\n/)) {
        if (line.trim()) logs.push(line.trim());
      }
    };
    child.stdout.on('data', onChunk);
    child.stderr.on('data', onChunk);
    activeChild = child;
    activeLogs.length = 0;
    return { child, pid: child.pid, logs };
  };

  const deviceName = 'Path B CPU Node';
  let nodeId = '';
  const evidence = {
    exe_sha256: nodeSha256,
    isolated_localappdata_relative: 'apps/node/.aether/v2-browser-node/localappdata-' + env.marker,
    pids: {},
    tasks: [],
  };

  try {
    // 1. Real pair via browser /?node=pair
    const pairProc = startNode(['pair', '--name', deviceName]);
    const userCode = await new Promise((accept, reject) => {
      let buf = '';
      const timer = setTimeout(() => reject(new Error('native node pair timed out waiting for user code')), 25000);
      const scan = chunk => {
        buf += chunk.toString('utf8');
        const m = /\b([A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5})\b/.exec(buf);
        if (m) { clearTimeout(timer); accept(m[1]); }
      };
      pairProc.child.stdout.on('data', scan);
      pairProc.child.stderr.on('data', scan);
      pairProc.child.once('exit', code => {
        clearTimeout(timer);
        reject(new Error('native node pair exited early with code ' + code));
      });
    });
    evidence.pids.pair = pairProc.pid;

    const pairPage = await contextA.page();
    try {
      await pairPage.front();
      await pairPage.goto('/?node=pair');
      await wait(pairPage, 'document.querySelector(".node-pair-input input")?.disabled === false', 'pair input ready');
      await fill(pairPage, '.node-pair-input input', userCode);
      await clickText(pairPage, '核对设备');
      await wait(pairPage, visible('.node-confirm strong', deviceName), 'pair confirm shows expected device name');
      check(await pairPage.evaluate('document.querySelector(".node-confirm button.primary")?.disabled === true'),
        'approve button enabled before consent checkbox');
      await pairPage.click('.node-confirm input[type=checkbox]');
      const approveOffset = pairPage.events.length;
      await clickText(pairPage, '明确授权此节点');
      await response(pairPage, approveOffset, '/api/nodes/pair/approve', 200, 'node pair approved');
    } finally {
      await pairPage.close();
    }

    const pairExit = await Promise.race([
      new Promise(r => pairProc.child.once('exit', r)),
      sleep(25000).then(() => 'timeout'),
    ]);
    check(pairExit === 0, 'native node pair did not exit 0 after approval (got ' + pairExit + ')');
    activeChild = null;

    // Verify DPAPI credential file was created ONLY inside isolatedLocalAppData
    const entries = await readdir(isolatedLocalAppData);
    const credFolder = entries.find(name => name.startsWith('AetherHubNodeModelFixture-'));
    check(Boolean(credFolder), 'expected DPAPI credential folder inside isolated LOCALAPPDATA');
    const credFiles = await readdir(join(isolatedLocalAppData, credFolder));
    check(credFiles.includes('node-auth.v2'), 'expected DPAPI node-auth.v2 file');
    evidence.dpapi_credential_saved = true;

    nodeId = await eventually(async () => {
      const list = expect(await accountA.call('GET', '/api/nodes'), 200, 'accountA nodes list');
      const found = (list.items ?? []).find(n => n.name === deviceName);
      return found?.id ?? null;
    }, 'enrolled node appears in API', 20000);
    check(/^node_[a-f0-9]{48}$/.test(nodeId), 'invalid node id');
    evidence.node_id_prefix = nodeId.slice(0, 12);

    // 2. Run --cpu-only (PID 1) and submit real cpu-summary-v1 via browser UI
    const run1 = startNode(['run', '--cpu-only']);
    evidence.pids.run1 = run1.pid;
    await eventually(async () => {
      const list = expect(await accountA.call('GET', '/api/nodes'), 200, 'poll node online');
      const n = (list.items ?? []).find(item => item.id === nodeId);
      return n?.status?.toLowerCase() === 'online' && n.capabilities?.includes('cpu-summary-v1') && !n.capabilities?.includes('chat-history-v1');
    }, 'native CPU-only node reported online without chat-history', 30000);

    const devPage = await contextA.page();
    try {
      const handoffAdapter = async (action, _name, payload) => {
        check(action === 'verify-task', 'unexpected handoff action');
        await eventually(() => {
          const parsed = parseNodeTaskLog(run1.logs, payload.taskId);
          return parsed.claimed && parsed.receipt;
        }, 'run1 stdout confirms CPU task claimed and receipt for ' + payload.taskId, 15000);
      };
      const task1 = await verifyLocalCpuSummaryTask(devPage, accountA, nodeId, handoffAdapter, deviceName);
      evidence.tasks.push({ phase: 'before_restart', task_id: task1.taskId, pid: run1.pid, summary_len: task1.summary.length });
      console.log('PASS native CPU node run1 (PID ' + run1.pid + ') completed browser-submitted cpu-summary-v1 ' + task1.taskId);

      // 3. Pause via CLI + Process restart (PID 2 != PID 1) + DPAPI credential reload + 2nd task
      const oldPid = await stopActive();
      const pauseProc = spawn(resolved, ['pause'], { stdio: ['ignore', 'pipe', 'pipe'], env: nodeEnv, windowsHide: true });
      const pauseExit = await Promise.race([
        new Promise(r => pauseProc.once('exit', r)),
        sleep(15000).then(() => 'timeout'),
      ]);
      check(pauseExit === 0, 'native node pause command failed (exit ' + pauseExit + ')');
      await eventually(async () => {
        const list = expect(await accountA.call('GET', '/api/nodes'), 200, 'check paused status');
        const n = (list.items ?? []).find(item => item.id === nodeId);
        return n?.status?.toLowerCase() === 'paused';
      }, 'node reported paused after stop+pause', 15000);
      evidence.paused_confirmed = true;

      const run2 = startNode(['run', '--cpu-only']);
      evidence.pids.run2 = run2.pid;
      check(run2.pid !== oldPid, 'restarted node PID must differ from prior PID');
      await eventually(async () => {
        const list = expect(await accountA.call('GET', '/api/nodes'), 200, 'poll node online after restart');
        const n = (list.items ?? []).find(item => item.id === nodeId);
        return n?.status?.toLowerCase() === 'online';
      }, 'restarted node reloaded DPAPI credential and returned online', 30000);

      const handoffAdapter2 = async (action, _name, payload) => {
        check(action === 'verify-task', 'unexpected handoff action');
        await eventually(() => {
          const parsed = parseNodeTaskLog(run2.logs, payload.taskId);
          return parsed.claimed && parsed.receipt;
        }, 'run2 stdout confirms CPU task claimed and receipt for ' + payload.taskId, 15000);
      };
      const task2 = await verifyLocalCpuSummaryTask(devPage, accountA, nodeId, handoffAdapter2, deviceName);
      check(task2.taskId !== task1.taskId, 'second task must have distinct task ID');
      evidence.tasks.push({ phase: 'after_restart', task_id: task2.taskId, pid: run2.pid, summary_len: task2.summary.length });
      console.log('PASS native CPU node restart (PID ' + oldPid + ' -> ' + run2.pid + ') reloaded DPAPI cred and completed ' + task2.taskId);
    } finally {
      await devPage.close();
    }

    // 4. Cross-account isolation on node
    expect(await accountB.call('GET', '/api/nodes/' + nodeId + '/tasks'), 404, 'accountB cannot read accountA node tasks');
    expect(await accountB.call('POST', '/api/nodes/' + nodeId + '/tasks', { kind: 'cpu-summary-v1', text: '越权测试。' }, { 'Idempotency-Key': 'iso_' + Date.now() }),
      404, 'accountB cannot submit task to accountA node');
    expect(await accountB.call('POST', '/api/nodes/' + nodeId + '/revoke', {}), 404, 'accountB cannot revoke accountA node');
    evidence.cross_account_node_isolated = true;

    // 5. Revoke node & confirm revoked credential fails on restart
    expect(await accountA.call('POST', '/api/nodes/' + nodeId + '/revoke', {}), 204, 'accountA revokes node');
    await stopActive();
    const run3 = startNode(['run', '--cpu-only']);
    evidence.pids.run3_after_revoke = run3.pid;
    const revokedExit = await Promise.race([
      new Promise(r => run3.child.once('exit', r)),
      sleep(20000).then(() => 'timeout'),
    ]);
    check(typeof revokedExit === 'number' && revokedExit !== 0, 'revoked node must exit non-zero (got ' + revokedExit + ')');
    activeChild = null;
    evidence.revoked_rejected_exit = revokedExit;
    console.log('PASS native CPU node cross-account isolation (404) and revoke rejection (exit ' + revokedExit + ')');
    return evidence;
  } finally {
    await stopActive();
  }
}

function parseArgs(args) {
  const opts = { instance: '', nodeExe: '' };
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--instance' && args[i + 1]) { opts.instance = args[++i]; }
    else if (args[i] === '--node-exe' && args[i + 1]) { opts.nodeExe = args[++i]; }
    else check(false, 'usage: node path-b-workbench.mjs --instance MARKER [--node-exe PATH]');
  }
  check(opts.instance, 'usage: node path-b-workbench.mjs --instance MARKER [--node-exe PATH]');
  return opts;
}

async function main() {
  checkPrivacyEnvironment();
  const opts = parseArgs(process.argv.slice(2));
  const env = await modelEnvironment(approvedMarker(opts.instance));
  const browser = await launch(env, { modelFixture: true });
  const ctxA = await browser.context();
  const ctxB = await browser.context();
  const summary = {
    instance: env.marker,
    origin: env.origin,
    timestamp: new Date().toISOString(),
    checks: {},
  };

  try {
    // 1. Operator configures platform OpenAI & Gemini + issues 2 invites
    const operator = await operatorLogin(env);
    await setupPlatformModel(operator, { name: '平台 OpenAI 夹具', providerKind: 'openai', modelId: 'gpt-fixture' });
    await setupPlatformModel(operator, { name: '平台 Gemini 夹具', providerKind: 'gemini', modelId: 'gemini-fixture' });
    const inviteA = (await issueInvite(operator)).code;
    const inviteB = (await issueInvite(operator)).code;
    expect(await operator.call('DELETE', '/api/session'), 204, 'operator logout');
    summary.checks.platform_catalog_configured = true;
    console.log('PASS operator configured platform OpenAI & Gemini pricing and issued 2 invites');

    // 2. Account A: Browser invited login + Personal OpenAI GPT 3 rounds (in /dashboard) + Platform GPT 3 rounds (in /dashboard/chat/gpt)
    const pageA = await ctxA.page();
    await pageA.size(1440, 900);
    const accountA = await browserInvitedLogin(env, pageA, 'path-b-web', inviteA);
    await configurePersonalModelUI(pageA, { name: '个人 OpenAI 夹具', providerKind: 'openai', modelId: 'gpt-fixture' });
    const accountAInferenceStart = Date.now();

    // Verify /dashboard main workbench direct chat (no client -> temporary chat) with Personal GPT 3 rounds
    await pageA.goto('/dashboard');
    await wait(pageA, `!!document.querySelector(${q(dashModelSelect)})`, 'dashboard model selector loaded');
    check(await pageA.evaluate(`document.querySelector(${q(dashModelSelect)})?.value === ""`),
      'dashboard must not auto-select a model');
    await pickModelOption(pageA, dashModelSelect, 'personal:', 'gpt-fixture');
    await clickText(pageA, '开启临时聊天');
    await clickText(pageA, '确认开启临时聊天');

    const pGpt1 = await sendUiTurn(pageA, {
      composerSelector: dashComposer, consentSelector: dashConsent, authBarSelector: dashAuthBar,
      submitSelector: dashSubmit, messagesSelector: dashMessages,
      prompt: 'personal gpt turn 1',
    });
    check(pGpt1.lastReply.includes('gpt-fixture') && pGpt1.lastReply.includes('第 1 轮'), 'personal GPT turn 1 reply mismatch');

    const pGpt2 = await sendUiTurn(pageA, {
      composerSelector: dashComposer, consentSelector: dashConsent, authBarSelector: dashAuthBar,
      submitSelector: dashSubmit, messagesSelector: dashMessages,
      prompt: '/fixture-long-zh', expectAuthCached: true,
    });
    check(pGpt2.utf8Bytes >= 24500, 'personal GPT /fixture-long-zh expected ~24576 rendered UTF-8 bytes, got ' + pGpt2.utf8Bytes);

    const pGpt3 = await sendUiTurn(pageA, {
      composerSelector: dashComposer, consentSelector: dashConsent, authBarSelector: dashAuthBar,
      submitSelector: dashSubmit, messagesSelector: dashMessages,
      prompt: '/fixture-follow-up-long-zh', expectAuthCached: true,
    });
    check(pGpt3.lastReply.includes('gpt-fixture') && pGpt3.lastReply.includes('第 3 轮'), 'personal GPT turn 3 follow-up mismatch');
    await verifyWalletBalance(pageA, accountA, 3000, '30.00');
    summary.checks.personal_gpt_3_turns = { turn2_bytes: pGpt2.utf8Bytes, wallet_minor_after: 3000 };
    console.log('PASS /dashboard personal OpenAI GPT 3 rounds (incl. 24576B long reply + follow-up), wallet unchanged 3000 minor');

    // Platform GPT 3 rounds in /dashboard/chat/gpt temporary chat
    await pageA.goto('/dashboard/chat/gpt');
    await clickText(pageA, '开启临时聊天');
    await clickText(pageA, '确认开启临时聊天');
    await pickModelOption(pageA, chatModelSelect, 'platform:', 'gpt-fixture');

    const platGpt1 = await sendUiTurn(pageA, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-billing-5', budgetPoints: '16.00',
    });
    check(platGpt1.lastReply.includes('gpt-fixture'), 'platform GPT turn 1 reply mismatch');
    await verifyWalletBalance(pageA, accountA, 2500, '25.00');

    const platGpt2 = await sendUiTurn(pageA, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-long', expectAuthCached: true,
    });
    check(platGpt2.utf8Bytes > 8000, 'platform GPT /fixture-long expected >8000 bytes, got ' + platGpt2.utf8Bytes);
    await verifyWalletBalance(pageA, accountA, 2495, '24.95');

    const platGpt3 = await sendUiTurn(pageA, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-follow-up-long', expectAuthCached: true,
    });
    check(platGpt3.lastReply.includes('gpt-fixture') && platGpt3.lastReply.includes('第 3 轮'), 'platform GPT turn 3 follow-up mismatch');
    await verifyWalletBalance(pageA, accountA, 2489, '24.89');
    summary.checks.platform_gpt_3_turns = { turn2_bytes: platGpt2.utf8Bytes, wallet_progression_minor: [3000, 2500, 2495, 2489] };
    console.log('PASS /dashboard/chat/gpt platform GPT 3 rounds (incl. >8KiB long reply + follow-up), exact balance 3000->2500->2495->2489 minor');

    // 3. Account B: Browser invited login + Personal Gemini 3 rounds + Platform Gemini 3 rounds (no client -> temporary chat)
    const pageB = await ctxB.page();
    await pageB.size(1440, 900);
    const accountB = await browserInvitedLogin(env, pageB, 'joint-peer', inviteB);
    await configurePersonalModelUI(pageB, { name: '个人 Gemini 夹具', providerKind: 'gemini', modelId: 'gemini-fixture' });

    await pageB.goto('/dashboard/chat/gemini');
    await clickText(pageB, '开启临时聊天');
    await clickText(pageB, '确认开启临时聊天');
    await pickModelOption(pageB, chatModelSelect, 'personal:', 'gemini-fixture');

    const pGem1 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: 'personal gemini turn 1',
    });
    check(pGem1.lastReply.includes('gemini-fixture') && pGem1.lastReply.includes('第 1 轮'), 'personal Gemini turn 1 mismatch');

    const pGem2 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-long', expectAuthCached: true,
    });
    check(pGem2.utf8Bytes > 8000, 'personal Gemini /fixture-long expected >8000 bytes, got ' + pGem2.utf8Bytes);

    const pGem3 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-follow-up-long', expectAuthCached: true,
    });
    check(pGem3.lastReply.includes('gemini-fixture') && pGem3.lastReply.includes('第 3 轮'), 'personal Gemini turn 3 follow-up mismatch');
    await verifyWalletBalance(pageB, accountB, 3000, '30.00');
    summary.checks.personal_gemini_3_turns = { turn2_bytes: pGem2.utf8Bytes, wallet_minor_after: 3000 };
    console.log('PASS /dashboard/chat/gemini personal Gemini 3 rounds (incl. >8KiB long reply + follow-up), wallet unchanged 3000 minor');

    // Start new temporary chat for Platform Gemini 3 rounds
    await clickText(pageB, '新对话', '.av-chat-top-actions button');
    await clickText(pageB, '清除并开始新对话');
    await clickText(pageB, '开启临时聊天');
    await clickText(pageB, '确认开启临时聊天');
    await pickModelOption(pageB, chatModelSelect, 'platform:', 'gemini-fixture');

    const platGem1 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-billing-035', budgetPoints: '16.00',
    });
    check(platGem1.lastReply.includes('gemini-fixture'), 'platform Gemini turn 1 mismatch');
    await verifyWalletBalance(pageB, accountB, 2965, '29.65');

    const platGem2 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-long', expectAuthCached: true,
    });
    check(platGem2.utf8Bytes > 8000, 'platform Gemini /fixture-long expected >8000 bytes, got ' + platGem2.utf8Bytes);
    await verifyWalletBalance(pageB, accountB, 2960, '29.60');

    const platGem3 = await sendUiTurn(pageB, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-follow-up-long', expectAuthCached: true,
    });
    check(platGem3.lastReply.includes('gemini-fixture') && platGem3.lastReply.includes('第 3 轮'), 'platform Gemini turn 3 follow-up mismatch');
    await verifyWalletBalance(pageB, accountB, 2954, '29.54');
    summary.checks.platform_gemini_3_turns = { turn2_bytes: platGem2.utf8Bytes, wallet_progression_minor: [3000, 2965, 2960, 2954] };
    console.log('PASS /dashboard/chat/gemini platform Gemini 3 rounds (incl. >8KiB long reply + follow-up), exact balance 3000->2965->2960->2954 minor');

    // Cross-account model isolation check
    const servicesA = expect(await accountA.call('GET', '/api/model-services'), 200, 'accountA model services');
    check(servicesA.items?.length >= 1, 'accountA missing personal service');
    expect(await accountB.call('GET', '/api/model-services/' + servicesA.items[0].id), 404, 'accountB cannot read accountA personal service');
    expect(await accountB.call('GET', '/api/platform/model-services'), 404, 'regular user cannot access platform admin API');
    summary.checks.cross_account_model_isolated = true;

    // 4. Native Windows CPU-only node test (if --node-exe provided, strictly isolated under apps/node/.aether/)
    if (opts.nodeExe) {
      summary.checks.native_cpu_node = await runIsolatedNativeCpuNode(env, ctxA, accountA, accountB, opts.nodeExe);
    }

    // 5. Platform failure (immediate release) & unknown outcome (read-only receipt, no auto-retry) on Account A
    const elapsedMs = Date.now() - accountAInferenceStart;
    if (elapsedMs < 62000) {
      const waitMs = 62000 - elapsedMs;
      console.log('WAIT accountA inference 1-min window (' + Math.ceil(waitMs / 1000) + 's)');
      await sleep(waitMs);
    }
    await pageA.front();
    await pageA.goto('/dashboard/chat/gpt');
    await clickText(pageA, '开启临时聊天');
    await clickText(pageA, '确认开启临时聊天');
    await pickModelOption(pageA, chatModelSelect, 'platform:', 'gpt-fixture');

    await sendUiTurn(pageA, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-rejected', budgetPoints: '16.00', expectedStatus: 502,
    });
    await wait(pageA, visible('.av-chat-transcript [role=alert]', '暂冻积分已释放'), 'rejected call released freeze notice');
    await verifyWalletBalance(pageA, accountA, 2489, '24.89');

    const unk = await sendUiTurn(pageA, {
      composerSelector: chatComposer, consentSelector: chatConsent, authBarSelector: chatAuthBar,
      submitSelector: chatSubmit, messagesSelector: chatMessages,
      prompt: '/fixture-outcome-unknown', expectAuthCached: true, expectedStatus: 502,
    });
    const unkKey = await wait(pageA, 'document.querySelector(".av-chat-receipt code")?.innerText', 'unknown op key displayed');
    check(await pageA.evaluate(`document.querySelector(${q(chatSubmit)})?.disabled === true`), 'submit must stay locked on unknown outcome');
    await clickText(pageA, '只读核对回执');
    await response(pageA, unk.offset, inferencePath + '/' + unkKey, 200, 'read-only receipt for unknown outcome');
    await wait(pageA, visible('.av-chat-receipt', '供应商结果待核实'), 'receipt shows pending_review');
    assertUnknownOutcome(pageA, unk.offset, unkKey);
    const wPending = await readWallet(accountA);
    check(wPending.balance_minor === 2489 && wPending.held_minor > 0 && wPending.available_minor === 2489 - wPending.held_minor,
      'unknown outcome should hold frozen minor without settling');
    await clickText(pageA, '清除并继续');
    summary.checks.platform_rejected_and_unknown = {
      rejected_balance_minor: 2489,
      unknown_held_minor: wPending.held_minor,
      unknown_available_minor: wPending.available_minor,
    };
    console.log('PASS platform /fixture-rejected immediate release (2489 minor) and /fixture-outcome-unknown read-only receipt (held ' + wPending.held_minor + ' minor, no auto-retry)');

    await env.audit();
    const outDir = await outputDirectory('path-b-workbench-');
    const outPath = join(outDir, 'summary.json');
    await writeFile(outPath, JSON.stringify(summary, null, 2) + '\n', 'utf8');
    console.log('EVIDENCE ' + outPath);
    console.log('PASS Path B Chromium Workbench + Platform Billing + Native CPU Node verification completed');
  } finally {
    await Promise.allSettled([ctxA.dispose(), ctxB.dispose()]);
    const traffic = browser.traffic();
    await browser.close();
    check(traffic.forbidden === 0 && traffic.deniedProxy === 0, 'browser attempted forbidden traffic outside .3 gateway');
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  await main().catch(safeFailure);
}
