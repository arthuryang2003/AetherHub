import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createInterface } from 'node:readline';
import { lstat, mkdir, mkdtemp, readFile, realpath } from 'node:fs/promises';
import { resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { authStart, authVerify, issueInvite, operatorLogin } from './api.mjs';
import { launch } from './chromium.mjs';
import { approvedMarker, check, cookieName, eventually, expect, mailbox, mailCode, primaryHeader,
  safeFailure, sessionFields, sleep, syntheticAddress, token } from './common.mjs';
import { checkPrivacyEnvironment, modelEnvironment } from './path-b-profile.mjs';

const role = 'path-b-web';
const firstDevice = 'Path B QA A';
const secondDevice = 'Path B QA B';
const history = '#av-chat-history-drawer';
const composer = '#av-chat-prompt';
const modelSelect = '.av-chat-model-row select';
const consent = '.av-chat-consent-bar input';
const authBar = '.av-chat-auth-bar';
const submit = '.av-chat-composer-dock button[type=submit]';
const availability = '.av-chat-status-strip [role=status]';
const transcript = '.av-chat-messages > li';
const conversationPath = '/api/chat/conversations';
const inferencePath = '/api/model-inference';
const modelName = 'gpt-fixture';
const serviceName = '路径 B 本地模型夹具';
const syntheticKey = 'aetherhub-synthetic-model-fixture-v1';
const text = JSON.stringify;
const visible = (selector, content) => '[...document.querySelectorAll(' + text(selector) + ')]'
  + '.some(e => e.getClientRects().length && e.innerText.includes(' + text(content) + '))';
const response = (page, offset, path, status, label) => eventually(() =>
  page.events.slice(offset).find(event => event.status === status &&
    (typeof path === 'string' ? event.pathname === path : path.test(event.pathname))), label, 35000);
const wait = (page, expression, label, timeout = 16000) => eventually(() => page.evaluate(expression), label, timeout);

async function markControl(page, content, selector) {
  await wait(page, '(() => {const controls = [...document.querySelectorAll(' + text(selector) + ')]'
    + '.filter(e => e.innerText.trim() === ' + text(content) + ' && e.getClientRects().length && !e.disabled);'
    + 'if (controls.length !== 1) return false;'
    + 'document.querySelector("[data-path-b-click]")?.removeAttribute("data-path-b-click");'
    + 'controls[0].setAttribute("data-path-b-click", ""); return true;})()', 'expected product control is available');
}

export async function clickText(page, content, selector = 'button') {
  await markControl(page, content, selector);
  await page.click('[data-path-b-click]');
}

async function fill(page, selector, value) {
  await page.click(selector);
  await page.key('a', 2);
  await page.text(value);
  await wait(page, 'document.querySelector(' + text(selector) + ')?.value === ' + text(value), 'product field accepts input');
}

async function select(page, selector, value) {
  await wait(page, '(() => {const e = document.querySelector(' + text(selector) + ');'
    + 'if (!e || e.disabled || ![...e.options].some(o => o.value === ' + text(value) + ' && !o.disabled)) return false;'
    + 'e.value = ' + text(value) + '; e.dispatchEvent(new Event("change", {bubbles:true})); return true;})()',
  'expected product selection is enabled');
  await wait(page, 'document.querySelector(' + text(selector) + ')?.value === ' + text(value), 'product selection applied');
}

function signed(env, value) {
  return (method, path, headers) => env.call(method, path, { headers: { ...headers, Cookie: cookieName + '=' + value } });
}

async function login(env, page, invite) {
  await page.front();
  await page.goto('/dashboard/models');
  const oldMail = new Set((await mailbox(env, role)).map(item => item.ID));
  check(invite ? oldMail.size === 0 : oldMail.size > 0, 'unexpected synthetic inbox state at sign-in');
  check(!(await page.sessionCookies()).some(cookie => cookie.name === cookieName), 'browser context already has a session');
  await clickText(page, '邮箱登录', 'main button');
  await fill(page, '#av-email', syntheticAddress(env, role));
  for (let attempt = 0; ; attempt++) {
    const offset = page.events.length;
    await page.click('dialog[open] form button.av-primary');
    const start = await eventually(() => page.events.slice(offset).find(e => e.pathname === authStart && e.status),
      'browser email start response', 35000);
    if (start.status === 202) break;
    check(attempt < 2 && start.status === 429 && Number.isInteger(start.retryAfter) &&
      start.retryAfter >= 1 && start.retryAfter <= 600, 'browser email start failed or throttle exceeded the fixture window');
    console.log('WAIT browser email rate limit (Retry-After ' + start.retryAfter + 's)');
    await sleep(start.retryAfter * 1000 + 500);
  }
  const { code } = await mailCode(env, role, oldMail);
  await fill(page, '#av-code', code);
  const offset = page.events.length;
  if (invite) {
    await page.click('dialog[open] form button.av-primary');
    await response(page, offset, authVerify, 400, 'first login requires an invite');
    await fill(page, '#av-invite', invite);
  }
  await page.click('dialog[open] form button.av-primary');
  await response(page, offset, authVerify, 200, 'email verification succeeds through the gateway');
  await wait(page, '!document.querySelector("dialog[open] #email-title")', 'sign-in dialog closes');
  check(!page.events.slice(offset).some(e => e.pathname === authStart), 'verification started a second email challenge');
  const cookies = (await page.sessionCookies()).filter(cookie => cookie.name === cookieName);
  const [cookie] = cookies;
  check(cookies.length === 1 && cookie.domain === '127.0.0.3' && cookie.secure && cookie.httpOnly &&
    cookie.sameSite === 'Lax' && cookie.path === '/' && cookie.expires > Date.now() / 1000 &&
    await page.evaluate('!document.cookie.includes(' + text(cookieName) + ')'), 'browser session cookie policy violated');
  const call = signed(env, cookie.value);
  const session = expect(await call('GET', '/api/session'), 200, 'signed-in browser session');
  sessionFields(session, 30);
  return { tenant: session.tenant_id, call };
}

async function configureModel(page) {
  await clickText(page, '新增', '.model-list button');
  await fill(page, '.model-form label input:not([type])', serviceName);
  await select(page, '.model-form select', 'hops');
  check(await page.evaluate('!document.querySelector(".model-form input[type=url]")'), 'Hops preset exposes a custom endpoint');
  await fill(page, '.model-form input[type=password]', syntheticKey);
  let offset = page.events.length;
  await clickText(page, '保存服务配置');
  await response(page, offset, '/api/model-services', 201, 'personal service created through the form');
  await clickText(page, '检查连接');
  offset = page.events.length;
  await clickText(page, '确认检查连接');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/connection$/, 200, 'synthetic Hops connection check');
  await clickText(page, '读取上游目录');
  offset = page.events.length;
  await clickText(page, '确认读取目录');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/models\/refresh$/, 200, 'read synthetic model catalog with separate consent');
  await wait(page, '(() => {const models = [...document.querySelectorAll(".model-discovery li code")].map(e => e.innerText).sort();'
    + 'return JSON.stringify(models) === ' + text(text(['claude-fixture', 'gemini-fixture', 'general-fixture', modelName])) + ';})()',
  'product displays exactly the four synthetic models');
  await clickText(page, '添加模型');
  await fill(page, 'form.model-inline-form label:first-child input[required]', modelName);
  const upstream = 'form.model-inline-form label:nth-child(2) input[required]';
  await fill(page, upstream, modelName);
  offset = page.events.length;
  await clickText(page, '保存模型');
  await response(page, offset, /^\/api\/model-services\/ms_[a-f0-9]+\/models$/, 201, 'synthetic model saved through the form');
}

function asNodes(value) {
  check(Array.isArray(value?.items), 'synthetic account device list shape');
  return value.items;
}

async function pairedDevice(context, env, account, handoff, name) {
  const page = await context.page();
  try {
    await page.goto('/?node=pair');
    await wait(page, 'document.querySelector(".node-pair-input input")?.disabled === false', 'eligible browser pairing form');
    const code = await handoff('pair', name);
    await env.audit();
    check(/^[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$/.test(code), 'masked device code has unexpected format');
    await fill(page, '.node-pair-input input', code);
    await clickText(page, '核对设备');
    await wait(page, visible('.node-confirm strong', name), 'browser shows the expected paired client label');
    check(await page.evaluate('document.querySelector(".node-confirm strong")?.innerText === ' + text(name) +
      ' && /Windows amd64/.test(document.querySelector(".node-confirm .node-card-heading p")?.innerText)'),
    'paired device metadata is not the expected Windows client');
    check(await page.evaluate('document.querySelector(".node-confirm button.primary")?.disabled === true'),
      'browser pairing approval was enabled before explicit permission');
    await page.click('.node-confirm input[type=checkbox]');
    const offset = page.events.length;
    await clickText(page, '明确授权此节点');
    await response(page, offset, '/api/nodes/pair/approve', 200, 'browser pairing approval receipt');
    await handoff('paired', name);
    return await eventually(async () => {
      const nodes = asNodes(expect(await account.call('GET', '/api/nodes'), 200, 'device enrollment list'));
      const matches = nodes.filter(node => node.name === name);
      check(matches.length <= 1, 'duplicate synthetic client label');
      const [device] = matches;
      if (device) check(/^node_[a-f0-9]{48}$/.test(device.id) && device.platform === 'windows' && device.arch === 'amd64',
        'enrolled client has unexpected identity or platform');
      return device?.id;
    }, 'paired client enrollment', 35000);
  } finally {
    await page.close();
  }
}

async function deviceReady(account, id, ready) {
  await eventually(async () => {
    const nodes = asNodes(expect(await account.call('GET', '/api/nodes'), 200, 'client device state'));
    const candidate = nodes.find(node => node.id === id);
    return candidate?.status?.toLowerCase() === 'online' && Boolean(candidate.capabilities?.includes('chat-history-v1')) === ready;
  }, ready ? 'client separately enabled storage and reported it online' : 'client online with storage unapproved', 120000);
}

export async function primaryStatus(account, expectedId, status) {
  await eventually(async () => {
    const result = await account.call('GET', '/api/chat/primary-device');
    const primary = expect(result, 200, 'main computer binding status');
    check(result.headers[primaryHeader.toLowerCase()] === 'required', 'gateway omitted the guarded chat protocol');
    check(primary.node_id === expectedId, 'primary device identity changed');
    if (status === 'offline') check(['available', 'offline'].includes(primary.status), 'disconnect must not pause the node');
    if (status === 'paused') check(primary.status === 'paused', 'pause must be confirmed by Core');
    return primary.status === status;
  }, 'main computer binding reports ' + status, 120000);
}

async function choosePrimary(page, account, id, replacing) {
  await page.front();
  await page.goto('/dashboard/devices');
  const beforeSelection = page.events.length;
  await select(page, '.av-primary-settings select', id);
  await clickText(page, replacing ? '更换主电脑' : '设为主电脑');
  await wait(page, visible('.av-primary-settings .av-chat-warning p', '历史仍保留在原电脑'), 'main computer confirmation warning');
  const offset = page.events.length;
  check(requestCount(page, '/api/chat/primary-device', 'PUT', beforeSelection) === 0,
    'selection wrote a binding before confirmation');
  await clickText(page, '确认指定主电脑');
  await response(page, offset, '/api/chat/primary-device', 200, 'main computer binding response');
  check(page.events.slice(offset).filter(e => e.pathname === '/api/chat/primary-device' && e.method === 'PUT').length === 1,
    'main computer selection must issue one binding update');
  await primaryStatus(account, id, 'available');
}

export async function verifyLocalCpuSummaryTask(page, account, nodeId, handoff, deviceName) {
  await page.front();
  await page.goto('/dashboard/devices');
  await wait(page, '!!document.querySelector("#local-tasks textarea") && !document.querySelector("#local-tasks textarea").disabled',
    'local CPU summary form is ready for online node', 35000);
  const beforeTasks = expect(await account.call('GET', '/api/nodes/' + nodeId + '/tasks'), 200, 'existing node tasks');
  const priorIds = new Set((beforeTasks.items ?? []).map(item => item.id));
  const summaryInput = '收集反馈。整理发版事项。校验节点任务回执一致性。';
  await fill(page, '#local-tasks textarea', summaryInput);
  const offset = page.events.length;
  await clickText(page, '明确分配给此节点', '#local-tasks button[type=submit]');
  await response(page, offset, '/api/nodes/' + nodeId + '/tasks', 201, 'browser submitted local CPU summary task');
  const created = await eventually(async () => {
    const listed = expect(await account.call('GET', '/api/nodes/' + nodeId + '/tasks'), 200, 'poll submitted node task');
    return (listed.items ?? []).find(item => !priorIds.has(item.id) && item.kind === 'cpu-summary-v1');
  }, 'newly submitted cpu-summary-v1 task appears in API', 20000);
  check(/^ntask_[0-9a-f]{48}$/.test(created.id), 'submitted task ID has invalid format');
  const completed = await eventually(async () => {
    const listed = expect(await account.call('GET', '/api/nodes/' + nodeId + '/tasks'), 200, 'poll completed node task');
    const row = (listed.items ?? []).find(item => item.id === created.id);
    return row?.status === 'SUCCEEDED' ? row : null;
  }, 'native node claimed and completed cpu-summary-v1 task ' + created.id, 60000);
  check(typeof completed.result?.summary === 'string' && completed.result.summary.trim().length > 0,
    'completed cpu-summary-v1 task missing non-empty summary');
  await wait(page, `(() => {
    const cards = [...document.querySelectorAll('#local-tasks .node-task')];
    const card = cards.find(c => c.querySelector('code')?.innerText.trim() === ${text(created.id)});
    return !!card && card.innerText.includes('已返回结果') &&
      card.querySelector('pre')?.innerText.trim() === ${text(completed.result.summary.trim())};
  })()`, 'browser displays exact matching task ID and completed summary', 35000);
  await handoff('verify-task', deviceName, { taskId: created.id });
  return { taskId: created.id, summary: completed.result.summary };
}

export async function assistant(page, id, label) {
  await page.front();
  await page.goto('/dashboard/chat');
  await clickText(page, label, '.av-assistant-grid a[href="/dashboard/chat/' + id + '"]');
  await wait(page, 'location.pathname === ' + text('/dashboard/chat/' + id) + ' && !!document.querySelector(' + text(composer) + ')',
    'assistant route and chat composer render');
}

async function chooseModel(page) {
  const value = await wait(page, '(() => {const e = document.querySelector(' + text(modelSelect) + ');'
    + 'const models = e && [...e.options].filter(o => o.value);'
    + 'return models?.length === 1 && models[0].innerText.includes(' + text(modelName) + ') && models[0].value;})()',
  'GPT offers exactly the configured synthetic model');
  await select(page, modelSelect, value);
  await wait(page, visible('.av-chat-consent-bar, .av-chat-auth-bar', '平台 0 积分'), 'product displays zero platform point disclosure');
}

function requestCount(page, path, method, offset = 0) {
  return page.events.slice(offset).filter(e => e.pathname === path && e.method === method).length;
}

function archiveWrite(e) {
  return e.method && e.method !== 'GET' && (e.pathname === conversationPath || e.pathname.startsWith(conversationPath + '/'));
}

export function assertNoArchiveWrites(page, offset) {
  check(!page.events.slice(offset).some(archiveWrite), 'temporary or rejected turn issued a history mutation');
}

async function dispatch(page, prompt) {
  const offset = page.events.length;
  await fill(page, composer, prompt);
  const needsConsent = await page.evaluate('!!document.querySelector(' + text(consent) + ')');
  if (needsConsent) {
    check(await page.evaluate('document.querySelector(' + text(consent) + ')?.checked === false && '
      + 'document.querySelector(' + text(submit) + ')?.disabled === true'), 'new turn can send before fee consent');
    await page.key('Enter', 2);
    check(requestCount(page, inferencePath, 'POST', offset) === 0, 'keyboard bypassed fee consent');
    await page.click(consent);
  } else {
    check(await page.evaluate('!!document.querySelector(' + text(authBar) + ')'), 'authorized turn missing active authorization bar');
  }
  await page.click(submit);
  return offset;
}

export const fixtureReply = turn => '[AetherHub 本机模拟] ' + modelName + ' · 第 ' + turn + ' 轮';

async function expectTranscript(page, turns) {
  await wait(page, 'JSON.stringify([...document.querySelectorAll(' + text(transcript) + ')].map(e => {'
    + 'const body = e.querySelector(".chat-content, :scope > p"); return (body ? body.innerText : e.innerText).trim();})) === '
    + text(text(turns)), 'rendered conversation must contain the exact expected turns in order', 35000);
}

async function savedReceipt(page, offset, creating) {
  const appendPath = /^\/api\/chat\/conversations\/[A-Za-z0-9_-]+\/messages$/;
  if (creating) await response(page, offset, conversationPath, 201, 'main computer conversation creation receipt');
  const append = await response(page, offset, appendPath, 200, 'main computer append receipt');
  await wait(page, visible('.av-chat-transcript [role=status]', '主电脑已保存'), 'product displays main computer save acknowledgement', 35000);
  check(requestCount(page, conversationPath, 'POST', offset) === Number(creating) &&
    page.events.slice(offset).filter(e => e.method === 'POST' && appendPath.test(e.pathname)).length === 1,
    'each saved turn needs exactly one append and only a new conversation needs create');
  return append.pathname.split('/')[4];
}

async function savedTurn(page, prompt, prior, creating = false) {
  const offset = await dispatch(page, prompt);
  await response(page, offset, inferencePath, 200, 'synthetic model completed');
  const id = await savedReceipt(page, offset, creating);
  let reply = fixtureReply(prior.length / 2 + 1);
  if (prompt === '/fixture-long-zh') {
    const remaining = 24 * 1024 - Buffer.byteLength(reply + '\n');
    reply += '\n' + '界'.repeat(Math.floor(remaining / 3)) + 'x'.repeat(remaining % 3);
  }
  const turns = [...prior, prompt, reply];
  await expectTranscript(page, turns);
  check(requestCount(page, inferencePath, 'POST', offset) === 1, 'one inference submission per saved turn');
  return { id, turns };
}

async function ensureHistoryOpen(page) {
  if (!await page.evaluate('!!document.querySelector(' + text(history) + ')')) {
    await clickText(page, '历史', '.av-chat-top-actions button');
    await wait(page, '!!document.querySelector(' + text(history) + ')', 'history drawer opens');
  }
}

async function refreshHistoryDrawer(page) {
  await ensureHistoryOpen(page);
  await clickText(page, '刷新', history + ' button');
}

async function openHistory(page, title, turns) {
  await ensureHistoryOpen(page);
  await clickText(page, title, history + ' li button');
  await expectTranscript(page, turns);
}

// Runs in the reader tab. A sidebar recent-feed read (limit=5) cannot prove a
// drawer refresh. Keep all titles in memory and return only match information.
function drawerMatches(selector, started, paged, titles, more) {
  const drawer = document.querySelector(selector);
  if (location.pathname !== '/dashboard/chat/gpt' || !drawer?.getClientRects().length ||
    drawer.querySelector('strong')?.innerText.trim() !== 'GPT · 本机历史') return false;
  const loaded = performance.getEntriesByType('resource').some(entry => {
    if (entry.startTime < started || entry.responseStatus !== 200 || entry.initiatorType !== 'fetch') return false;
    const url = new URL(entry.name);
    return url.origin === location.origin && url.pathname === '/api/chat/conversations' &&
      url.searchParams.get('assistant') === 'gpt' && url.searchParams.get('limit') === '20' &&
      url.searchParams.has('cursor') === paged;
  });
  const enabled = button => button.getClientRects().length && !button.disabled;
  const controls = [...drawer.querySelectorAll('button')];
  const list = drawer.querySelector('ul.av-history-list');
  if (!loaded || !list?.getClientRects().length ||
    !controls.some(b => b.innerText.trim() === '刷新' && enabled(b))) return false;
  const next = controls.find(b => b.innerText.trim() === '加载更多会话');
  const rows = [...list.querySelectorAll('li button')];
  return !!next === more && (!next || enabled(next)) && rows.length === titles.length &&
    rows.every((row, i) => enabled(row) && row.textContent === titles[i]);
}

export async function verifyTemporaryHistory(page, account, node, expected, savedId) {
  await ensureHistoryOpen(page);
  await wait(page, visible(history + ' strong', 'GPT · 本机历史'), 'visible GPT history before refresh');
  const rows = [];
  const cursors = new Set();
  const ids = new Set();
  let cursor;
  do {
    await markControl(page, cursor ? '加载更多会话' : '刷新', history + ' button');
    const started = await page.evaluate('performance.now()');
    const offset = page.events.length;
    await page.click('[data-path-b-click]');
    await response(page, offset, conversationPath, 200, 'successful history drawer read');
    check(requestCount(page, conversationPath, 'GET', offset) > 0, 'missing fresh history GET');

    // Independently read the same guarded device. A stale but still visible list
    // cannot stand in for an empty, failed or incomplete refresh.
    const path = conversationPath + '?assistant=gpt&limit=20' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '');
    const list = expect(await account.call('GET', path, { [primaryHeader]: node }), 200, 'guarded history list');
    check(Array.isArray(list?.items) && list.items.length > 0 && list.items.length <= 20, 'missing history page');
    for (const item of list.items) {
      check(item?.assistant === 'gpt' && typeof item.title === 'string' && typeof item.id === 'string' &&
        !ids.has(item.id), 'unexpected or repeated history row');
      ids.add(item.id);
      rows.push(item);
    }
    const next = list.next_cursor;
    check(next === null || (typeof next === 'string' && /^[A-Za-z0-9_-]{1,512}$/.test(next) &&
      !cursors.has(next)), 'invalid or repeated history cursor');
    if (next) cursors.add(next);
    const args = [history, started, !!cursor, rows.map(row => row.title), !!next];
    await wait(page, '(' + drawerMatches + ')(...' + text(args) + ')', 'current GPT history drawer matches fresh page', 35000);
    cursor = next;
  } while (cursor);
  const matching = title => rows.filter(row => row.title === title);
  const original = matching(expected.title);
  const retained = matching(expected.retained);
  check(original.length === 1 && original[0].id === expected.id, 'known history missing or duplicated');
  check(matching(expected.abandoned).length === 0, 'abandoned temporary history was archived');
  check(savedId === undefined ? retained.length === 0 : retained.length === 1 && retained[0].id === savedId,
    'retained temporary history count or identity differs');
}

// Ignore response records and the separate authorization POST, never a receipt read.
function inferenceRequests(events) {
  return events.filter(e => e.method && (e.pathname === inferencePath || e.pathname.startsWith(inferencePath + '/')) &&
    !(e.method === 'POST' && e.pathname === inferencePath + '/authorizations'));
}

function submission(event) {
  return event?.method === 'POST' && event.pathname === inferencePath;
}

export function assertUnknownOutcome(page, offset, key, end = page.events.length) {
  check(Number.isInteger(offset) && Number.isInteger(end) && offset >= 0 && offset < end && end <= page.events.length,
    'invalid unknown receipt event range');
  const events = page.events.slice(offset, end);
  const requests = inferenceRequests(events);
  check(/^mi_[a-f0-9]{48}$/.test(key) && requests.length === 2 && submission(requests[0]) &&
    requests[1].method === 'GET' && requests[1].pathname === inferencePath + '/' + key,
    'unknown result must query the original operation once without reposting');
  check(!events.some(archiveWrite), 'unknown outcome issued a history mutation');
}

export function assertAbandonedTurn(page, unknown, boundary) {
  assertUnknownOutcome(page, unknown.offset, unknown.key, boundary);
  const requests = inferenceRequests(page.events.slice(boundary));
  check(requests.length === 1 && submission(requests[0]), 'abandoned turn repeated inference or queried a receipt');
  assertNoArchiveWrites(page, boundary);
}

async function unknownOutcome(page, turns) {
  const offset = await dispatch(page, '/fixture-outcome-unknown');
  await response(page, offset, inferencePath, 502, 'model fixture reported outcome unknown');
  const key = await wait(page, 'document.querySelector(".av-chat-receipt code")?.innerText', 'original inference operation shown');
  await wait(page, visible('.av-chat-transcript [role=alert]', '供应商结果未确认'), 'unknown result warning');
  check(await page.evaluate('document.querySelector(' + text(submit) + ')?.disabled === true'), 'unknown outcome did not lock repeat send');
  await clickText(page, '只读核对回执');
  await response(page, offset, inferencePath + '/' + key, 200, 'read-only original inference receipt');
  await wait(page, visible('.av-chat-receipt [role=status]', '待核实'), 'read-only receipt displays unknown state');
  await expectTranscript(page, turns);
  await clickText(page, '清除并继续');
  check(await page.evaluate('document.querySelector(' + text(composer) + ')?.value === ""'), 'uncertain prompt not cleared by explicit action');
  assertUnknownOutcome(page, offset, key);
  return { offset, key };
}

async function refreshPrimary(page, statusText) {
  await page.front();
  if (!await page.evaluate('!!document.querySelector(".av-primary-expand")')) {
    await page.click('.av-primary-toggle');
    await wait(page, '!!document.querySelector(".av-primary-expand")', 'primary controls expanded');
  }
  await markControl(page, '刷新主电脑', '.av-primary-expand button');
  const offset = page.events.length;
  await page.click('[data-path-b-click]');
  await response(page, offset, '/api/chat/primary-device', 200, 'fresh primary response after refresh');
  check(requestCount(page, '/api/chat/primary-device', 'GET', offset) > 0, 'primary refresh missing GET');
  await wait(page, visible(availability, statusText), 'assistant shows the current main computer status', 35000);
}

const temporaryStatus = '临时聊天（仅本页保留）';
const manualSave = '保存本页对话到主电脑';

export async function recoverTemporary(page, account, node, offset) {
  await primaryStatus(account, node, 'available');
  await refreshPrimary(page, temporaryStatus);
  await wait(page, visible('.av-chat-transcript button', manualSave), 'recovered client offers manual save');
  const result = await account.call('GET', '/api/chat/primary-device');
  const current = expect(result, 200, 'primary after temporary recovery');
  check(result.headers[primaryHeader.toLowerCase()] === 'required' && current.node_id === node &&
    current.status === 'available', 'temporary recovery lost the available primary');
  check(await page.evaluate(visible(availability, temporaryStatus)), 'recovery left temporary mode');
  assertNoArchiveWrites(page, offset);
}

export function checkTemporarySave(page, offset, confirmation, id) {
  const writes = page.events.slice(confirmation).filter(archiveWrite);
  check(!page.events.slice(offset, confirmation).some(archiveWrite) && writes.length === 2 &&
    writes.every(e => e.method === 'POST') && writes[0].pathname === conversationPath &&
    writes[1].pathname === conversationPath + '/' + id + '/messages', 'manual save requires one confirmed create then append');
  const requests = inferenceRequests(page.events.slice(offset));
  check(requests.length === 1 && submission(requests[0]) &&
    requestCount(page, inferencePath, 'POST', confirmation) === 0, 'temporary save repeated inference or queried a receipt');
}

export async function saveTemporary(page, offset) {
  await page.front();
  await clickText(page, manualSave, '.av-chat-transcript button');
  await markControl(page, '确认保存', '.av-chat-transcript button');
  check(await page.evaluate(visible(availability, temporaryStatus)), 'temporary mode ended before confirmation');
  assertNoArchiveWrites(page, offset);
  const confirmation = page.events.length;
  await page.click('[data-path-b-click]');
  const id = await savedReceipt(page, confirmation, true);
  checkTemporarySave(page, offset, confirmation, id);
  return {id, confirmation};
}

async function lockedHistory(page, oldPrompt) {
  await ensureHistoryOpen(page);
  await wait(page, visible(history + ' [role=status]', '本机历史已锁定'), 'unavailable computer locks history');
  check(await page.evaluate('!document.querySelector(' + text(history + ' ul') + ') && !document.querySelector(' +
    text(transcript) + ') && document.querySelector(' + text(composer) + ')?.disabled === true && '
    + '!document.querySelector(".av-chat-page").innerText.includes(' + text(oldPrompt) + ')'),
  'locked history still exposes saved content or permits input before temporary opt-in');
}

async function temporaryTurn(page, prompt) {
  const offset = page.events.length;
  await clickText(page, '开启临时聊天');
  check(await page.evaluate('document.querySelector(' + text(composer) + ')?.disabled === true'),
    'temporary input enabled before confirmation');
  await clickText(page, '确认开启临时聊天');
  await wait(page, visible(availability, '临时聊天'), 'temporary mode status appears');
  await chooseModel(page);
  const submitted = await dispatch(page, prompt);
  await response(page, submitted, inferencePath, 200, 'temporary synthetic inference completed');
  await expectTranscript(page, [prompt, fixtureReply(1)]);
  await wait(page, visible('.av-chat-messages small', '仅本页'), 'temporary turns are marked page-only');
  check(requestCount(page, inferencePath, 'POST', offset) === 1, 'temporary turn repeated the inference request');
  assertNoArchiveWrites(page, offset);
  return offset;
}

function auditBrowser(browser) {
  const traffic = browser.traffic();
  check(traffic.forbidden === 0 && traffic.deniedProxy === 0, 'browser attempted traffic outside the approved local gateway');
}

export async function runBrowserPath(env, browser, { handoff, scenario = 'full', includeReplacement = true }) {
  const one = await browser.context();
  const two = await browser.context();
  try {
    const a = await one.page();
    let b = await two.page();
    const operator = await operatorLogin(env);
    let first, main;
    try {
      const { code: invite } = await issueInvite(operator);
      first = await login(env, a, invite);
      await configureModel(a);
      console.log('PASS Web invited registration and synthetic Hops configuration');
      main = await pairedDevice(one, env, first, handoff, firstDevice);
      const foreignNodes = asNodes(expect(await operator.call('GET', '/api/nodes'), 200, 'foreign device list'));
      check(!foreignNodes.some(node => node.id === main), 'device visible to another account');
      expect(await operator.call('GET', '/api/nodes/' + main + '/tasks'), 404, 'foreign node tasks denied');
    } finally {
      expect(await operator.call('DELETE', '/api/session'), 204, 'operator session revoked');
    }
    await handoff('without-consent', firstDevice);
    await env.audit();
    await deviceReady(first, main, false);
    await a.front();
    await a.goto('/dashboard/devices');
    await wait(a, visible('.av-primary-settings [role=status]', '尚未指定主电脑'), 'browser shows unbound main computer');
    check(await a.evaluate('document.querySelector(".av-primary-settings select")?.options.length === 1'),
      'device without client storage consent appeared as an eligible main computer');
    await handoff('enable', firstDevice);
    await env.audit();
    await deviceReady(first, main, true);
    await choosePrimary(a, first, main, false);
    console.log('PASS Web authorized a paired Windows client only after its separate storage consent');

    const cpuTask = await verifyLocalCpuSummaryTask(a, first, main, handoff, firstDevice);
    console.log('PASS browser-initiated cpu-summary-v1 task matched node claim/receipt and browser result (' + cpuTask.taskId + ')');

    await assistant(a, 'gpt', 'GPT');
    await chooseModel(a);
    const title = 'QA-A-' + token().slice(0, 12);
    const round1 = await savedTurn(a, title, [], true);
    const round2 = await savedTurn(a, '/fixture-long-zh', round1.turns);
    check(round1.id === round2.id, 'second saved turn created or changed the conversation');
    const second = await login(env, b);
    check(second.tenant === first.tenant, 'second context did not restore the same account');
    await assistant(b, 'gpt', 'GPT');
    await openHistory(b, title, round2.turns);
    await chooseModel(b);
    const round3 = await savedTurn(b, '/fixture-follow-up-long-zh', round2.turns);
    check(round3.id === round2.id, 'cross-browser continuation changed the saved conversation');
    await b.goto('/dashboard/account');
    const logout = b.events.length;
    await clickText(b, '退出登录');
    await response(b, logout, '/api/session', 204, 'browser logout revoked its session');
    expect(await second.call('GET', '/api/session'), 401, 'prior browser session after logout');
    await b.close();
    b = await two.page();
    const restored = await login(env, b);
    check(restored.tenant === first.tenant, 'email re-login returned a different account');
    await assistant(b, 'gpt', 'GPT');
    await openHistory(b, title, round3.turns);
    console.log('PASS two independent browser contexts saved, recovered, re-authenticated and continued the same conversation');

    // Native node process restart recovery proof
    const restartInfo = await handoff('restart', firstDevice);
    await env.audit();
    check(restartInfo?.oldPid > 0 && restartInfo.newPid > 0 && restartInfo.oldPid !== restartInfo.newPid,
      'native restart must spawn a fresh process PID');
    await primaryStatus(restored, main, 'available');
    await refreshPrimary(b, '聊天存储可用');
    await refreshHistoryDrawer(b);
    await openHistory(b, title, round3.turns);
    console.log('PASS native Windows node process restart recovered persisted conversation history');

    if (scenario === 'full') {
      await a.front();
      await refreshHistoryDrawer(a);
      await openHistory(a, title, round3.turns);
      await chooseModel(a);
      const unknown = await unknownOutcome(a, round3.turns);
      console.log('PASS unknown inference outcome was queried read-only using its original operation');

      await primaryStatus(first, main, 'available');
      await handoff('pause', firstDevice);
      await env.audit();
      await primaryStatus(first, main, 'paused');
      await refreshPrimary(a, '主电脑已暂停');
      await lockedHistory(a, title);
      await handoff('enable', firstDevice);
      await env.audit();
      await primaryStatus(first, main, 'available');
      await refreshPrimary(a, '聊天存储可用');
      await openHistory(a, title, round3.turns);

      await primaryStatus(first, main, 'available');
      await handoff('disconnect', firstDevice);
      await env.audit();
      await primaryStatus(first, main, 'offline');
      await refreshPrimary(a, '主电脑离线');
      await lockedHistory(a, title);
      await refreshPrimary(b, '主电脑离线');
      await lockedHistory(b, title);
      const abandoned = 'QA-D-' + token().slice(0, 12);
      const retained = 'QA-E-' + token().slice(0, 12);
      await a.front();
      // One shared boundary: all pause, reconnect and offline events still belong to the unknown turn.
      const abandonedOffset = a.events.length;
      assertUnknownOutcome(a, unknown.offset, unknown.key, abandonedOffset);
      await temporaryTurn(a, abandoned);
      await b.front();
      const retainedOffset = await temporaryTurn(b, retained);
      check(!await b.evaluate(visible('.av-chat-transcript', '保存本页对话到主电脑')), 'offline chat offered manual save');
      await a.close();
      assertAbandonedTurn(a, unknown, abandonedOffset);

      await handoff('enable', firstDevice);
      await env.audit();
      await recoverTemporary(b, restored, main, retainedOffset);
      const reader = await one.page();
      await assistant(reader, 'gpt', 'GPT');
      const expectedHistory = {title, id: round3.id, abandoned, retained};
      await verifyTemporaryHistory(reader, first, main, expectedHistory);
      await openHistory(reader, title, round3.turns);
      const manual = await saveTemporary(b, retainedOffset);
      check(manual.id !== round3.id, 'temporary save overwrote saved history');
      await reader.front();
      await verifyTemporaryHistory(reader, first, main, expectedHistory, manual.id);
      await openHistory(reader, retained, [retained, fixtureReply(1)]);
      await assistant(reader, 'gemini', 'Gemini');
      await ensureHistoryOpen(reader);
      await wait(reader, visible(history, '此助手在主电脑上还没有会话记录。'), 'assistant histories remain separate');
      check(!await reader.evaluate(visible(history, title)) && !await reader.evaluate(visible(history, retained)),
        'GPT content leaked into another assistant history');
      await assistant(reader, 'gpt', 'GPT');
      await verifyTemporaryHistory(reader, first, main, expectedHistory, manual.id);
      await openHistory(reader, title, round3.turns);
      checkTemporarySave(b, retainedOffset, manual.confirmation, manual.id);
      assertAbandonedTurn(a, unknown, abandonedOffset);
      console.log('PASS pause and disconnect locked history, temporary chats remained isolated and restore required explicit save');

      if (includeReplacement) {
        const replacement = await pairedDevice(two, env, restored, handoff, secondDevice);
        check(replacement !== main, 'replacement must be a separate paired client');
        await handoff('enable', secondDevice);
        await env.audit();
        await deviceReady(restored, replacement, true);
        await choosePrimary(b, restored, replacement, true);
        await refreshPrimary(reader, '聊天存储可用');
        await ensureHistoryOpen(reader);
        await wait(reader, visible(history, '此助手在主电脑上还没有会话记录。'), 'replacement computer has independent saved history');
        check(!await reader.evaluate(visible('.av-chat-page', title)) && !await reader.evaluate(visible('.av-chat-page', retained)) &&
          !await reader.evaluate('!!document.querySelector(' + text(transcript) + ')'), 'previous machine content remained visible after replacement');
        const old = await first.call('GET', conversationPath + '/' + round3.id + '?assistant=gpt', { [primaryHeader]: main });
        expect(old, 409, 'old main computer guard rejected after replacement', 'chat_primary_changed');
        await choosePrimary(b, restored, main, true);
        await refreshPrimary(reader, '聊天存储可用');
        await openHistory(reader, title, round3.turns);
        console.log('PASS replacement refused prior computer access; reselecting the original recovered its saved copy');
      }
    }
    const wallet = expect(await first.call('GET', '/api/wallet'), 200, 'zero-fee synthetic model wallet');
    check(wallet.balance_points === 30 && wallet.available_points === 30 && wallet.held_points === 0,
      'synthetic model changed the platform wallet');
  } finally {
    await Promise.allSettled([one.dispose(), two.dispose()]);
    auditBrowser(browser);
  }
}

// Parse native node stdout/stderr lines for real CPU task claim & receipt IDs (never logs secrets or chat bodies).
export function parseNodeTaskLog(lines, expectedTaskId) {
  let claimed = false;
  let receipt = false;
  for (const line of lines) {
    const match = /CPU task (claimed|receipt)(?:: | id=)([\w-]+)(?: (?:status=)?(\w+))?(?:\s|$)/.exec(line);
    if (!match || match[2] !== expectedTaskId) continue;
    if (match[1] === 'claimed') claimed = true;
    if (match[1] === 'receipt' && match[3] === 'SUCCEEDED') receipt = true;
  }
  return { claimed, receipt };
}

async function verifyNodeExecutable(exePath) {
  check(typeof exePath === 'string' && exePath.length > 0, 'native node executable path required (--node-exe)');
  const resolved = resolve(exePath);
  const info = await lstat(resolved).catch(() => null);
  check(info?.isFile() && !info.isSymbolicLink() && info.size > 0, 'native node executable missing or symlink');
  const real = await realpath(resolved);
  check(process.platform === 'win32' ? real.toLowerCase() === resolved.toLowerCase() : real === resolved,
    'native node executable path must not redirect');
  const sha256 = createHash('sha256').update(await readFile(resolved)).digest('hex');
  return { path: resolved, sha256 };
}

export async function createNativeNodeHandoff({ nodeExe, secondNodeExe }) {
  const primary = await verifyNodeExecutable(nodeExe);
  const secondary = secondNodeExe ? await verifyNodeExecutable(secondNodeExe) : null;
  console.log('INFO native node exe SHA-256: ' + primary.sha256);
  // Only CLI credentials/locks are redirected. DPAPI and chat still require a dedicated test user.
  const base = fileURLToPath(new URL('./.local/', import.meta.url));
  await mkdir(base, { recursive: true });
  check(resolve(await realpath(base)).toLowerCase() === resolve(base).toLowerCase(), 'redirected native test directory');
  const profiles = new Map();
  for (const [name, bin] of [[firstDevice, primary], [secondDevice, secondary]]) {
    if (bin) profiles.set(name, { bin, dir: await mkdtemp(resolve(base, 'native-')) });
  }
  const driver = nativeLifecycle(async (name, args) => {
    const profile = profiles.get(name);
    check(profile, 'native test profile is missing');
    const { bin, dir } = profile;
    check((await verifyNodeExecutable(bin.path)).sha256 === bin.sha256, 'native node changed during test');
    return spawn(bin.path, args, {
      env: { ...process.env, LOCALAPPDATA: dir },
      stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true,
    });
  });
  return { ...driver, primarySha256: primary.sha256 };
}

// The only injected boundary in self-tests is creation of a test-owned process.
export function nativeLifecycle(start, timeout = 35000, stopTimeout = 8000) {
  const workers = new Map();
  const owned = new Set();
  const previous = new Map();

  async function launch(name, args) {
    const child = await start(name, args);
    const entry = { child, pid: child.pid, kind: args[0], logs: [], closed: false, failed: false };
    owned.add(entry);
    entry.done = new Promise(resolve => {
      child.on('error', () => { entry.failed = true; });
      child.once('close', (code, signal) => {
        entry.closed = true;
        entry.code = code;
        entry.signal = signal;
        owned.delete(entry);
        resolve();
      });
    });
    child.stderr.resume(); // Never retain diagnostics, credentials or arbitrary CLI output.
    const lines = createInterface({ input: child.stdout });
    lines.on('line', line => {
      if (entry.kind === 'pair') {
        const code = /^This device code expires soon\. Do not share it: ([A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5})$/.exec(line);
        if (code) entry.pairCode = code[1];
        if (line.startsWith('Paired. Run ')) entry.saved = true;
      } else if (entry.kind === 'pause') {
        if (line === 'Paused.') entry.confirmed = true;
      } else {
        if (line === 'Paused by account; local worker stopped.') entry.paused = true;
        if (line === (args.includes('--chat-history') ? 'Running: fixed CPU tasks with chat storage enabled.' :
          'Running: fixed CPU tasks only. No GPU or telemetry transmission.')) entry.ready = true;
        if (/^CPU task (claimed|receipt): [a-z0-9_]+( [A-Z]+)?$/.test(line)) entry.logs.push(line);
      }
    });
    check(Number.isSafeInteger(entry.pid) && entry.pid > 0, 'native process failed to start');
    return entry;
  }

  function alive(entry) {
    check(entry && !entry.failed && !entry.closed && entry.child.exitCode === null && entry.child.signalCode === null,
      'native process exited unexpectedly');
  }

  async function waitClosed(entry, limit, label) {
    let timer;
    try {
      await Promise.race([entry.done, new Promise(resolve => { timer = setTimeout(resolve, limit); })]);
      check(entry.closed && !entry.failed, label + ' failed or timed out');
    } finally {
      clearTimeout(timer);
    }
  }

  async function stop(entry, cleanup = false) {
    if (!cleanup) alive(entry);
    check(entry.child.kill('SIGKILL'), 'could not terminate owned test process');
    await waitClosed(entry, stopTimeout, 'native termination');
    check(entry.signal === 'SIGKILL' || (process.platform === 'win32' && entry.code === 1),
      'unexpected native termination status');
  }

  async function handoff(action, name, payload = {}) {
    const current = workers.get(name);
    if (action === 'pair') {
      check(!current && !previous.has(name), 'duplicate native pairing');
      const pair = await launch(name, ['pair', '--name', name]);
      workers.set(name, pair);
      const code = await eventually(() => {
        alive(pair);
        return pair.pairCode;
      }, 'native pairing code', timeout);
      delete pair.pairCode;
      return code;
    }
    if (action === 'paired') {
      check(current?.kind === 'pair', 'no native pairing in progress');
      await waitClosed(current, timeout, 'native credential persistence');
      check(current.code === 0 && current.saved, 'native pairing did not persist credentials');
      workers.delete(name);
      previous.set(name, current.pid);
      return;
    }
    if (action === 'verify-task') {
      check(current?.kind === 'run' && payload.taskId, 'native task verification requires an active runner and task');
      await eventually(() => {
        alive(current);
        const parsed = parseNodeTaskLog(current.logs, payload.taskId);
        return parsed.claimed && parsed.receipt;
      }, 'native task claim and receipt', 15000);
      return { verified: true, taskId: payload.taskId };
    }
    if (action === 'pause' || action === 'disconnect' || action === 'restart') {
      check(current?.kind === 'run' && current.ready, 'native transition requires a ready worker');
      alive(current);
      if (action === 'pause') {
        const command = await launch(name, ['pause']);
        await waitClosed(command, timeout, 'native pause command');
        check(command.code === 0 && command.confirmed, 'native pause was not acknowledged');
        await waitClosed(current, timeout, 'paused worker exit');
        check(current.code === 0 && current.paused, 'worker did not confirm the server pause');
      } else {
        await stop(current);
      }
      workers.delete(name);
      previous.set(name, current.pid);
      if (action !== 'restart') return { oldPid: current.pid };
    } else {
      check(action === 'enable' || action === 'without-consent', 'unsupported native transition');
      check(previous.has(name) && (!current || current.kind === 'run'), 'native pairing incomplete');
      if (current) {
        await stop(current);
        previous.set(name, current.pid);
      }
    }
    const oldPid = previous.get(name);
    const args = ['run', '--cpu-only'];
    if (action !== 'without-consent') args.push('--chat-history');
    const entry = await launch(name, args);
    workers.set(name, entry);
    check(entry.pid !== oldPid, 'native process PID was reused');
    await eventually(() => {
      alive(entry);
      return entry.ready;
    }, 'native worker initial heartbeat', timeout);
    console.log('INFO native ' + action + ' PID ' + oldPid + ' -> ' + entry.pid);
    return { oldPid, newPid: entry.pid, pid: entry.pid };
  }

  async function dispose() {
    const unexpected = [...workers.values()].some(entry => entry.failed || entry.closed || entry.child.exitCode !== null || entry.child.signalCode !== null);
    const results = await Promise.allSettled([...owned].map(entry =>
      entry.child.exitCode !== null || entry.child.signalCode !== null || entry.child.killed ?
        waitClosed(entry, stopTimeout, 'native cleanup') : stop(entry, true)));
    check(results.every(result => result.status === 'fulfilled') && owned.size === 0, 'native cleanup incomplete');
    check(!unexpected, 'native process exited unexpectedly');
  }
  return { handoff, dispose };
}

function parseCliArgs(args) {
  const opts = { scenario: 'full', instance: '', nodeExe: '', secondNodeExe: '' };
  for (let i = 0; i < args.length; i++) {
    const flag = args[i];
    const value = args[i + 1];
    if (flag === '--instance' && value) { opts.instance = value; i++; }
    else if (flag === '--node-exe' && value) { opts.nodeExe = value; i++; }
    else if (flag === '--second-node-exe' && value) { opts.secondNodeExe = value; i++; }
    else if (flag === '--scenario' && (value === 'basic' || value === 'full')) { opts.scenario = value; i++; }
    else check(false, 'usage: node path-b-browser.mjs --instance MARKER --node-exe PATH [--scenario basic|full] [--second-node-exe PATH]');
  }
  check(opts.instance && opts.nodeExe,
    'usage: node path-b-browser.mjs --instance MARKER --node-exe PATH [--scenario basic|full] [--second-node-exe PATH]');
  return opts;
}

async function main() {
  checkPrivacyEnvironment();
  const opts = parseCliArgs(process.argv.slice(2));
  const env = await modelEnvironment(approvedMarker(opts.instance));
  const driver = await createNativeNodeHandoff({
    nodeExe: opts.nodeExe,
    secondNodeExe: opts.secondNodeExe || undefined,
  });
  let browser;
  try {
    browser = await launch(env, { modelFixture: true });
    await runBrowserPath(env, browser, {
      handoff: driver.handoff,
      scenario: opts.scenario,
      includeReplacement: Boolean(opts.secondNodeExe),
    });
  } finally {
    try { await driver.dispose(); } finally { if (browser) await browser.close(); }
  }
  console.log('PASS Path B ' + opts.scenario + (opts.secondNodeExe && opts.scenario === 'full' ?
    ' including device replacement' : ' (device replacement not tested)'));
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  await main().catch(safeFailure);
}
