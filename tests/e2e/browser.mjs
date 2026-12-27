import { join } from 'node:path';
import { approvedMarker, check, cookieName, environment, eventually, expect, finishAudit, mailbox, mailCode, outputDirectory,
  safeFailure, sessionFields, sleep, syntheticAddress } from './common.mjs';
import { anonymousWindows, issueInvite, operatorLogin, runPages } from './api.mjs';
import { launch } from './chromium.mjs';

const viewports = [[1707, 980], [1440, 900], [1280, 720], [390, 844]];
const landingCTA = '.av-hero-actions button';
const balance = '.av-top a[href="/dashboard/wallet"]';
const result = '.copy-result pre';
const trial = '.av-demo [role="tabpanel"]:not([hidden]) .av-demo-foot a';
const productSelector = '.av-fields textarea:first-of-type';
const sourceSelector = '.av-fields textarea[name="script"]';
const reviewSelector = '.av-fields button[type="submit"], .av-fields button:not([type])';
const quote = JSON.stringify;

const wait = (page, code, label, duration) => eventually(() => page.evaluate(code), label, duration);
const present = (page, selector) => wait(page, '!!document.querySelector(' + quote(selector) + ')', 'expected page control');
const contains = (page, selector, text, label, duration) =>
  wait(page, 'document.querySelector(' + quote(selector) + ')?.textContent.includes(' + quote(text) + ')', label, duration);
const pathIs = (page, path) => wait(page, 'location.pathname === ' + quote(path), 'navigation to ' + path);

async function fill(page, selector, text) {
  await page.click(selector);
  await page.key('a', 2);
  await page.text(text);
  await wait(page, 'document.querySelector(' + quote(selector) + ')?.value === ' + quote(text), 'edited field value');
}

function mutations(events) {
  return events.filter(({ method, pathname }) =>
    ['POST', 'PUT', 'PATCH', 'DELETE', 'WEBSOCKET'].includes(method) && pathname.startsWith('/api/'));
}

async function landing(page, dir) {
  const start = page.events.length;
  await page.reduce();
  for (const [width, height] of viewports) {
    await page.size(width, height);
    await page.goto('/');
    await present(page, '.av-demo');
    await page.evaluate('document.fonts.ready.then(() => true)');
    const metrics = await page.evaluate('(() => { const box = e => e.getBoundingClientRect(); ' +
      'const h = document.querySelector("h1"); const cta = document.querySelector(".av-hero-actions button"); ' +
      'return { heading: h?.textContent, titleBottom: h && box(h).bottom, ctaBottom: cta && box(cta).bottom, ' +
      'width: innerWidth, height: innerHeight, scrollWidth: document.documentElement.scrollWidth, ' +
      'demoTop: box(document.querySelector(".av-demo")).top }; })()');
    check(metrics.width === width && metrics.height === height, 'browser viewport differs from requested dimensions');
    check(metrics.heading?.includes('一台电脑') && metrics.heading.includes('一支 AI 团队') &&
      metrics.titleBottom <= height && metrics.ctaBottom <= height, 'headline or primary action below first viewport');
    check(metrics.scrollWidth <= width, 'home has horizontal overflow at ' + width + 'px');
    if (width === 1280) check(metrics.demoTop >= 0 && metrics.demoTop < height, '1280×720 does not show the demo top');
    if (width === 390) {
      check(metrics.scrollWidth === 390, '390px mobile layout overflows');
    }
    await page.screenshot(join(dir, 'home-' + width + 'x' + height + '.png'));
    console.log('PASS home ' + width + 'x' + height + ' first viewport and screenshot');
  }

  await page.size(1440, 900);
  await page.goto('/');
  await page.click('#av-scene-1');
  await contains(page, '#av-scene-panel-1:not([hidden])', '轻装出发', 'CPU app demo feedback');
  await page.key('ArrowRight');
  await present(page, '#av-scene-2[aria-selected="true"]');
  await page.key('Home');
  await present(page, '#av-scene-0[aria-selected="true"]');
  check(!await page.evaluate('document.querySelector(".av-demo button[aria-label=暂停演示]") !== null'),
    'reduced motion still exposes automatic playback');
  check(!mutations(page.events.slice(start)).length, 'demo caused a same-origin API mutation or socket');
}

async function animation(context) {
  const page = await context.page();
  try {
    await page.size(1440, 900);
    await page.cdp('Page.addScriptToEvaluateOnNewDocument', { source: [
      'globalThis.e2ePaints = 0;',
      'const original = CanvasRenderingContext2D.prototype.clearRect;',
      'CanvasRenderingContext2D.prototype.clearRect = function (...args) {',
      '  if (this.canvas.classList.contains("av-aurora")) globalThis.e2ePaints++;',
      '  return original.apply(this, args);',
      '};',
    ].join('\n') });
    await page.front();
    await page.goto('/');
    await wait(page, 'e2ePaints > 3', 'foreground aurora paints');
    const offset = page.events.length;
    await page.click('.av-demo button[aria-label="暂停演示"]');
    await present(page, '.av-demo button[aria-label="继续演示"]');
    await page.evaluate('document.activeElement.blur(); document.querySelector("h1").scrollIntoView({block:"start"}); true');
    await sleep(10500);
    await present(page, '#av-scene-0[aria-selected="true"]');
    check(!mutations(page.events.slice(offset)).length, 'demo playback caused an API mutation or socket');

    const other = await context.page();
    try {
      await other.front();
      await wait(page, 'document.visibilityState === "hidden"', 'original page hidden by a second Chromium tab');
      await sleep(500);
      const stopped = await page.evaluate('e2ePaints');
      await sleep(1100);
      check(await page.evaluate('e2ePaints') === stopped, 'aurora kept drawing while backgrounded');
      await page.front();
      await wait(page, 'document.visibilityState === "visible" && e2ePaints > ' + stopped, 'aurora resumes when visible');
    } finally {
      await other.close();
    }
    await page.reduce();
    await sleep(500);
    const reduced = await page.evaluate('e2ePaints');
    await sleep(1100);
    check(await page.evaluate('e2ePaints') === reduced, 'aurora kept drawing with prefers-reduced-motion');
  } finally {
    await page.close();
  }
}

async function keyboardDialog(page) {
  await page.goto('/');
  // Focus the opener by keyboard so dialog focus restoration has a stable reference.
  for (let count = 0; count < 20; count++) {
    if (await page.evaluate('document.activeElement.matches(' + quote(landingCTA) + ')')) break;
    await page.key('Tab');
  }
  check(await page.evaluate('document.activeElement.matches(' + quote(landingCTA) + ')'), 'main action unreachable by Tab');
  await page.key('Enter');
  await wait(page, 'document.activeElement.id === "av-email"', 'keyboard opens login with focused email');
  for (const modifiers of [0, 8, 0, 8, 0, 8]) {
    await page.key('Tab', modifiers);
    check(await page.evaluate('!!document.activeElement.closest("dialog[open]")'), 'Tab focus escaped the modal');
  }
  await page.key('Escape');
  await wait(page, '!document.querySelector("dialog[open]") && document.activeElement.matches(' + quote(landingCTA) + ')',
    'Escape dismisses dialog and restores opener focus');
}

async function anonymousDownload(env, page) {
  await anonymousWindows(env);
  await page.goto('/download');
  await contains(page, 'main', '内测', 'anonymous download explains internal testing');
  await wait(page, `[...document.querySelectorAll("main button")]
    .some(button => !button.disabled && button.textContent.includes("登录") && button.getClientRects().length)`,
  'anonymous download has a sign-in action');
  check(await page.evaluate(`!document.querySelector('main a[download], main a[href*="/api/node/downloads"], main a[href$=".exe"]')
    && !/[a-f0-9]{64}|条款版本|同意并下载/i.test(document.querySelector("main").innerText)`),
  'anonymous download page displays package or terms information');
}

const inviteControl = `[...document.querySelectorAll("dialog[open] label")]
  .find(label => label.textContent.includes("邀请码") && label.control?.getClientRects().length)?.control`;

async function login(env, page, first, points, invite, role = 'browser') {
  const previous = new Set((await mailbox(env, role)).map(item => item.ID));
  await wait(page, 'document.activeElement.id === "av-email"', 'email autofocus');
  await page.text(syntheticAddress(env, role));
  let started;
  for (let attempt = 0; attempt <= 2; attempt++) {
    const offset = page.events.length;
    started = Date.now();
    await page.key('Enter');
    const response = await eventually(() => page.events.slice(offset)
      .find(event => event.pathname === '/api/auth/email/start' && event.status), 'browser email start response', 21000);
    if (response.status === 202) break;
    check(response.status === 429 && attempt < 2, 'browser email start HTTP ' + response.status + ' expected 202');
    check(Number.isInteger(response.retryAfter) && response.retryAfter >= 1 && response.retryAfter <= 3600,
      'invalid browser email start Retry-After');
    console.log('INFO browser email start throttled; waiting ' + response.retryAfter + ' seconds from Retry-After');
    await wait(page, 'document.querySelector("dialog[open] form .av-primary")?.disabled === false',
      'browser permits retry after server cooldown', response.retryAfter * 1000 + 3500);
  }
  await wait(page, 'document.activeElement.id === "av-code"', 'code autofocus');
  const countdown = 'Number(/重新发送（(\\d+) 秒）/.exec(document.querySelector(".av-dialog-links button:last-child")?.textContent)?.[1])';
  const initial = await wait(page, countdown, 'resend countdown appears');
  check(initial <= 60 && await page.evaluate('document.querySelector(".av-dialog-links button:last-child").disabled'),
    'resend countdown outside cooldown or resend still enabled');
  await wait(page, countdown + ' < ' + initial, 'resend countdown decreases');
  const { code } = await mailCode(env, role, previous);
  await page.paste(code.slice(0, 3) + ' ' + code.slice(3));
  await wait(page, 'document.getElementById("av-code")?.value === ' + quote(code), 'paste normalized to six digits');
  const verificationOffset = page.events.length;
  if (first) {
    const needsPrompt = !(await page.evaluate('!!(' + inviteControl + ')'));
    if (needsPrompt) await page.key('Enter');
    const selector = await wait(page, `(() => {
      const input = ${inviteControl};
      return input?.id && !input.disabled ? "#" + CSS.escape(input.id) : "";
    })()`, 'first login displays an editable invitation field');
    if (needsPrompt) check(page.events.slice(verificationOffset).some(event =>
      event.pathname === '/api/auth/email/verify' && event.status === 400), 'invite prompt did not follow a rejected email verification');
    check(typeof invite === 'string', 'browser first login requires an operator-issued invite');
    await page.click(selector);
    // This CDP command runs in memory. Never snapshot the open authentication dialog.
    await page.text(invite);
  }
  await page.key('Enter');
  await wait(page, '!document.querySelector("#email-title")', 'login closed after verification');
  const verification = page.events.slice(verificationOffset);
  check(verification.some(event => event.pathname === '/api/auth/email/verify' && event.status === 200) &&
    !verification.some(event => event.pathname === '/api/auth/email/start'), 'invite retry did not finish with the original email challenge');
  const auth = (await page.sessionCookies()).find(cookie => cookie.name === cookieName);
  check(auth?.httpOnly && auth.secure && auth.sameSite === 'Lax' && auth.path === '/' && auth.expires > Date.now() / 1000,
    'browser session cookie policy or persistence');
  check(await page.evaluate('!document.cookie.includes(' + quote(cookieName) + ')'), 'session cookie is readable by browser scripts');
  const call = (method, path) => env.call(method, path, { headers: { Cookie: cookieName + '=' + auth.value } });
  const session = expect(await call('GET', '/api/session'), 200, 'browser cookie session');
  sessionFields(session, points);
  check(first ? previous.size === 0 : previous.size === 1, 'login did not use the expected synthetic mailbox sequence');
  return { started, call, tenant: session.tenant_id };
}

async function dashboard(page, dir) {
  for (const [width, height] of viewports) {
    await page.size(width, height);
    await page.goto('/dashboard');
    await present(page, '.av-composer');
    await present(page, '.av-composer-actions select');
    check(await page.evaluate('document.querySelector(".av-composer-actions select")?.value === ""'),
      'dashboard main input must not auto-select a paid model');
    await present(page, 'a[href="/dashboard/devices#local-tasks"]');
    await contains(page, balance, '30', 'new-user console balance');
    await page.evaluate('document.fonts.ready.then(() => true)');
    const geometry = '(() => { const main = document.querySelector(".av-main").getBoundingClientRect(); ' +
      'const box = document.querySelector(".av-composer").getBoundingClientRect(); const side = ' +
      'document.querySelector(".av-sidebar").getBoundingClientRect(); const mid = b => (b.left + b.right) / 2; ' +
      'return { centered: Math.abs(mid(main) - mid(box)) <= 4, composer: box.width, side: side.width, ' +
      'scrollWidth: document.documentElement.scrollWidth, viewport: innerWidth }; })()';
    const original = await page.evaluate(geometry);
    check(original.viewport === width && original.scrollWidth <= width && original.composer <= 769 && original.centered,
      'dashboard layout overflows or composer is not centered at ' + width + 'px');
    if (width === 1280) {
      await page.click('.av-sidebar [aria-label="收起侧栏"]');
      await wait(page, '(' + geometry + ').side <= 65', 'sidebar collapsed');
      const compact = await page.evaluate(geometry);
      check(compact.centered && compact.side < original.side, 'composer did not recenter after sidebar collapse');
      await page.screenshot(join(dir, 'dashboard-collapsed-1280x720.png'));
      await page.click('.av-sidebar [aria-label="展开侧栏"]');
      await wait(page, '(' + geometry + ').side >= 255', 'sidebar expanded');
    }
    await page.screenshot(join(dir, 'dashboard-' + width + 'x' + height + '.png'));
    console.log('PASS dashboard ' + width + 'x' + height + ' layout and screenshot');
  }
}

// Targeted runs hold a real response in this tab only. No payloads are changed.
function holdMarketResponse(path) {
  const fetch = window.fetch.bind(window);
  let release;
  const ready = new Promise(resolve => { release = resolve; });
  window.marketGate = {held: false, release};
  window.fetch = async (...args) => {
    const response = await fetch(...args);
    if (new URL(response.url).pathname === path) {
      window.marketGate.held = true;
      await ready;
    }
    return response;
  };
}

async function market(page, account, order = 'natural') {
  const search = '.av-market-filter input[type="search"]';
  const category = '.av-market-filter select';
  const card = '.av-market-grid a[href="/dashboard/apps/copywriter"]';
  const app = expect(await account.call('GET', '/api/apps'), 200, 'market catalog').items.find(item => item.id === 'copywriter');
  const selected = app?.category || app?.kind;
  check(selected && selected !== 'all', 'missing copywriter category');
  const session = '!!document.querySelector(' + quote(balance) + ')';
  const matches = `query: document.querySelector(${quote(search)})?.value === "copywriter",
    category: document.querySelector(${quote(category)})?.value === ${quote(selected)},
    card: document.querySelectorAll(".av-market-grid a").length === 1 &&
      !!document.querySelector(${quote(card)})?.getClientRects().length`;
  const state = () => page.evaluate(`({${matches}, session: ${session},
    restoring: !!document.querySelector(".av-top .av-restoring"),
    rebuilt: window.marketRoot !== document.querySelector(".av-console"),
    y: scrollY, maxY: document.documentElement.scrollHeight - innerHeight, clickY: window.marketClickY})`);
  const trace = {order};
  await page.size(390, 320);
  const held = order === 'catalog-first' ? '/api/session' : '/api/apps';
  const script = order !== 'natural' && await page.cdp('Page.addScriptToEvaluateOnNewDocument', {
    source: `(${holdMarketResponse})(${quote(held)})`,
  });
  try {
    await page.goto('/dashboard/market');
    if (script) {
      await wait(page, 'window.marketGate?.held', 'delayed market response');
      if (order === 'session-first') {
        await wait(page, session, 'session before catalog');
        await page.evaluate('window.marketGate.release()');
      }
    }
    if (order === 'catalog-first') {
      await contains(page, 'main [aria-busy="true"]', '正在恢复会话', 'catalog arrived during session restore');
      await page.evaluate('window.marketRoot = document.querySelector(".av-console"); true');
      trace.pending = await state();
      check(trace.pending.restoring && !trace.pending.session &&
        await page.evaluate('!document.querySelector(".av-market-filter, .av-market-grid a")'),
      'market allowed interaction before actor resolution');
      await page.evaluate('window.marketGate.release()');
    }
    await present(page, card);
    if (order !== 'catalog-first') await page.evaluate('window.marketRoot = document.querySelector(".av-console"); true');
    trace.ready = await state();
    check(trace.ready.session && !trace.ready.restoring, 'market interactive without restored session');
    await fill(page, search, 'copywriter');
    await page.evaluate(`(() => { const field = document.querySelector(${quote(category)});
      field.value = ${quote(selected)}; field.dispatchEvent(new Event("change", { bubbles: true })); })()`);
    await page.evaluate('new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))');
    trace.filtered = await state();
    check(trace.filtered.query && trace.filtered.category && trace.filtered.card, 'market filters not applied after paint');
    trace.before = await page.evaluate(`(() => {
      document.querySelector(${quote(card)}).addEventListener('click', () => { window.marketClickY = scrollY; }, {once:true});
      window.scrollTo(0, document.documentElement.scrollHeight);
      return scrollY;
    })()`);
    check(trace.before > 0, 'market test viewport did not produce a nonzero scroll offset');
    await page.click(card);
    await pathIs(page, '/dashboard/apps/copywriter');
    trace.click = await page.evaluate('window.marketClickY');
    check(trace.click > 0, 'missing nonzero market click position');
    trace.delta = trace.click - trace.before;
    await page.click('.av-page > a.av-back[href="/dashboard/market"]');
    await pathIs(page, '/dashboard/market');
    await eventually(async () => {
      const view = trace.returned = await state();
      return view?.session && view.query && view.category && view.card && view.y > 0 &&
        Math.abs(view.y - trace.before) <= 4 && Math.abs(view.y - trace.click) <= 4;
    }, 'market restores session, query, category, card and scroll');
  } finally {
    console.log('INFO market', JSON.stringify(trace));
    if (script) {
      await page.evaluate('window.marketGate?.release()');
      await page.cdp('Page.removeScriptToEvaluateOnNewDocument', script);
    }
  }
}

async function recommendedApp(page, account) {
  await page.size(1440, 900);
  await page.goto('/dashboard');
  const catalog = expect(await account.call('GET', '/api/apps'), 200, 'catalog for browser recommendation');
  const target = catalog.items.find(app => app.id === 'livetalking');
  check(target?.name, 'catalog does not expose the digital presenter');
  const start = page.events.length;
  await fill(page, '.av-composer textarea', '我要做数字人直播和语音播报');
  await page.click('.av-recommend');
  const opened = 'location.pathname === "/dashboard/apps/livetalking"';
  await wait(page, opened + ' || !!document.querySelector(".av-candidates article")', 'recommendation opens or offers a public app');
  if (!(await page.evaluate(opened))) {
    const pick = await page.evaluate('[...document.querySelectorAll(".av-candidates article h2")]' +
      '.findIndex(heading => heading.textContent.trim() === ' + quote(target.name) + ')');
    check(Number.isInteger(pick) && pick >= 0 && pick < 3, 'public digital presenter absent from the recommendation choices');
    await page.click('.av-candidates article:nth-child(' + (pick + 1) + ') button');
    await pathIs(page, '/dashboard/apps/livetalking');
  }
  await contains(page, balance, '30', 'recommendation leaves balance at 30');
  const writes = mutations(page.events.slice(start));
  check(writes.length === 1 && writes[0].method === 'POST' && writes[0].pathname === '/api/assist/recommend',
    'recommendation performed a task mutation or called model inference');
}

async function submit(page, product, loss = false) {
  await fill(page, productSelector, product);
  await page.click(reviewSelector);
  await contains(page, 'dialog[open]', '免费执行', 'free CPU confirmation states zero-cost execution');
  await contains(page, 'dialog[open]', '不冻结也不扣除积分', 'free CPU confirmation states zero hold and zero charge');
  if (loss) page.dropRunReceipt();
  await page.click('dialog[open] .av-primary');
}

async function invalidWorkflowField(page, field, message) {
  const before = page.events.length;
  await page.click(reviewSelector);
  await wait(page, `(() => {
    const field = document.querySelector(${quote(field)});
    const descriptions = (field?.getAttribute('aria-describedby') ?? '').split(' ');
    return field === document.activeElement && field.getAttribute('aria-invalid') === 'true' &&
      descriptions.map(id => document.getElementById(id))
        .some(error => error?.getClientRects().length && error.innerText.includes(${quote(message)}));
  })()`, 'invalid workflow field is focused and has a visible explanatory error');
  check(!(await page.evaluate('!!document.querySelector("dialog[open]")')), 'invalid workflow reached confirmation');
  check(!mutations(page.events.slice(before)).length, 'invalid workflow made an API mutation');
}

async function browserWallet(account) {
  return expect(await account.call('GET', '/api/wallet'), 200, 'workflow account wallet');
}

async function workflowResult(page, account, task) {
  const balanceBefore = await browserWallet(account);
  const before = page.events.length;
  await page.click(reviewSelector);
  await contains(page, 'dialog[open] h2', task.action, 'workflow-specific confirmation labels the intended action');
  await contains(page, 'dialog[open]', '免费执行', 'free CPU workflow confirmation states zero-cost execution');
  await contains(page, 'dialog[open]', '不冻结也不扣除积分', 'free CPU workflow confirmation states zero hold and zero charge');
  check(!mutations(page.events.slice(before)).length, 'workflow mutated data before confirmation');
  await page.click('dialog[open] .av-primary');
  const output = await wait(page, 'document.querySelector(' + quote(result) + ')?.textContent', 'workflow displays a result', 45000);
  check(output.includes(task.expected), 'workflow output is missing expected source-derived text');
  const events = page.events.slice(before);
  const writes = mutations(events).filter(event =>
    ['/api/instances', '/api/runs', '/api/model-inference'].includes(event.pathname));
  check(writes.length === 2 && writes.every(event => event.method === 'POST') &&
    writes[0].pathname === '/api/instances' && writes[1].pathname === '/api/runs' &&
    writes.every(write => events.filter(event => event.pathname === write.pathname && event.status === 201).length === 1),
    'workflow must create one instance and one run without model inference');
  const history = await page.evaluate('document.querySelector(".av-outcome a[href^=\'/dashboard/runs/\']")?.pathname');
  check(/^\/dashboard\/runs\/[a-zA-Z0-9_-]+$/.test(history ?? ''), 'workflow produced no history link');
  const id = history.split('/').at(-1);
  const detail = expect(await account.call('GET', '/api/runs/' + id), 200, 'workflow run detail');
  check(detail.id === id && detail.app_id === task.id && detail.status === 'SUCCEEDED' && detail.spent_points === 0 &&
    detail.result?.source === task.engine && detail.result.text === output &&
    detail.config?.product === task.topic && detail.config.script === task.source,
    'workflow needs an exact stored input, zero spend, and a complete successful result');
  const wallet = await browserWallet(account);
  const charges = wallet.items.filter(entry => entry.type === 'charge' && entry.run_id === id);
  check(wallet.balance_points === balanceBefore.balance_points && wallet.available_points === wallet.balance_points &&
    wallet.held_points === 0 && charges.length === 0,
    'free CPU workflow must leave balance unchanged with zero holds and zero charges');

  const savedRuns = await runPages(account.call);
  const read = page.events.length;
  await page.click('.av-outcome a[href=' + quote(history) + ']');
  await pathIs(page, history);
  await wait(page, `(() => {
    const fields = document.querySelectorAll('.av-run-input dd');
    return fields[0]?.textContent === ${quote(task.topic)} &&
      fields[1]?.textContent === ${quote(task.source || '—')} &&
      document.querySelector(${quote(result)})?.textContent === ${quote(output)};
  })()`, 'browser history preserves the exact original input and full result');
  check(!mutations(page.events.slice(read)).some(event => /^\/api\/(?:instances|runs)(?:\/|$)/.test(event.pathname)) &&
    JSON.stringify(await runPages(account.call)) === JSON.stringify(savedRuns) &&
    JSON.stringify(await browserWallet(account)) === JSON.stringify(wallet), 'opening workflow history submitted or charged a run');
}

async function offlineWorkflows(env, page, report) {
  const operator = await operatorLogin(env);
  let invite;
  try { invite = (await issueInvite(operator)).code; }
  finally { expect(await operator.call('DELETE', '/api/session'), 204, 'operator session cleanup'); }
  await page.size(1440, 900);
  await page.goto('/');
  await page.click(landingCTA);
  const account = await login(env, page, true, 30, invite, 'browser-workflow');
  try {
    check((await runPages(account.call)).length === 0, 'workflow account must have no previous runs');
    const csv = ['sample_id,amount', ...Array.from({ length: 500 }, (_, i) => `test-item-${i + 1},${i + 1}`)].join('\n');
    for (const task of [
      { id: 'csv-insights', heading: '填写 CSV 分析任务', label: '分析主题', sourceLabel: 'CSV 数据', action: '分析 CSV',
        topic: '合成订单数据', source: csv, expected: '数据行：500；列数：2；完全重复行：0。' },
      { id: 'knowledge-digest', heading: '填写检索任务', label: '检索问题', sourceLabel: '待检索原文', action: '检索原文',
        topic: 'warranty', source: '\n\nWarranty applies to the synthetic item.\n\nUnrelated sample detail.',
        expected: '[原文第 3 行] Warranty applies to the synthetic item.' },
    ]) {
      await report(task.id + ' form, required source, real result and exact read-only history', async () => {
        await page.goto('/dashboard/apps/' + task.id);
        await contains(page, '.av-detail-grid section h2', task.heading, 'application-specific workflow heading');
        await wait(page, `(() => {
          const topic = document.querySelector(${quote(productSelector)});
          const source = document.querySelector(${quote(sourceSelector)});
          return topic?.labels[0]?.textContent.trim() === ${quote(task.label)} &&
            source?.required && source.labels[0]?.textContent.trim() === ${quote(task.sourceLabel + '（必填）')};
        })()`, 'workflow labels and required source');
        await fill(page, productSelector, task.topic);
        await invalidWorkflowField(page, sourceSelector, '请粘贴' + task.sourceLabel);
        await fill(page, sourceSelector, task.source);
        await workflowResult(page, account, { ...task, engine: 'offline' });
      });
    }
    await report('copywriter rejects 121 Unicode code points and settles a 120-code-point run', async () => {
      await page.goto('/dashboard/apps/copywriter');
      const topic = '🧪' + '样'.repeat(117) + '水杯';
      await fill(page, productSelector, topic + '瓶');
      await invalidWorkflowField(page, productSelector, '当前 121 字 / 364 字节');
      await fill(page, productSelector, topic);
      await workflowResult(page, account, {
        id: 'copywriter', topic, source: '', action: '生成商品文案', engine: 'template', expected: topic,
      });
    });
  } finally {
    expect(await account.call('DELETE', '/api/session'), 204, 'workflow browser session cleanup');
  }
}

async function templatePath(env, page, context, report, dir, marketOnly) {
  const operator = await operatorLogin(env);
  let invite;
  try { invite = (await issueInvite(operator)).code; }
  finally { expect(await operator.call('DELETE', '/api/session'), 204, 'operator session cleanup'); }
  await page.size(1440, 900);
  await page.goto('/');
  await page.click('#av-scene-1');
  await page.click(trial);
  await pathIs(page, '/dashboard/apps/copywriter');
  await page.click('.av-detail-grid .av-primary');
  const account = await login(env, page, true, 30, invite);
  await pathIs(page, '/dashboard/apps/copywriter');
  await wait(page, 'document.querySelector(' + quote(productSelector) + ')?.value.includes("水杯")', 'demo intent and sample survived login');
  await page.goto('/dashboard');
  const previousDocument = await page.evaluate('performance.timeOrigin');
  await page.cdp('Page.reload');
  await wait(page, 'performance.timeOrigin !== ' + previousDocument + ' && document.readyState === "complete"', 'new document after reload');
  await contains(page, balance, '30', 'refresh restored new account');
  const second = await context.page();
  await second.size(1440, 900);
  await second.goto('/dashboard');
  await contains(second, balance, '30', 'new tab restored the same session');
  await report('dashboard viewports and collapsed sidebar', () => dashboard(second, dir));
  await report('browser recommends public digital presenter without starting a task', () => recommendedApp(second, account));
  await report('market restores search, category and scroll', () => market(second, account));
  if (marketOnly) {
    for (const order of ['session-first', 'catalog-first']) {
      await report('market ' + order, () => market(second, account, order));
    }
    expect(await account.call('DELETE', '/api/session'), 204, 'market session cleanup');
    return;
  }
  await report('devices page exposes local pairing and CPU summary entry', async () => {
    await second.size(1440, 900);
    await second.goto('/dashboard/devices');
    await contains(second, 'main', '设备中心', 'devices page renders');
    await contains(second, 'main', '主电脑', 'primary device settings visible');
  });
  await page.front();
  await page.goto('/dashboard/apps/copywriter?example=1');
  const product = 'E2E 轻便水杯，合成规格 500 mL';
  await submit(page, product);
  const output = await wait(page, 'document.querySelector(' + quote(result) + ')?.textContent.trim()', 'template displays a result', 45000);
  await contains(page, '.copy-result', '模板', 'template result label');
  await contains(page, balance, '30', 'free CPU copywriter keeps balance at 30');
  await page.evaluate('Object.defineProperty(navigator.clipboard, "writeText", { configurable: true, ' +
    'value: async text => { globalThis.e2eCopied = text; } }); true');
  await page.click('.copy-result button:first-of-type');
  await wait(page, 'globalThis.e2eCopied === ' + quote(output), 'copy action sends full text to Clipboard API');
  const history = await page.evaluate('document.querySelector(".av-outcome a[href^=\'/dashboard/runs/\']")?.pathname');
  check(/^\/dashboard\/runs\/[a-zA-Z0-9_-]+$/.test(history ?? ''), 'template produced no history link');
  await page.goto('/dashboard/account');
  await page.click('.av-page .av-actions button:first-child');
  await present(page, '.av-top button.av-button, .av-site-actions button');
  expect(await account.call('GET', '/api/session'), 401, 'old browser cookie after logout');
  await second.front();
  await present(second, '.av-top button.av-button');
  await second.close();
  console.log('PASS Mailpit sign-in intent, refresh, new tab, free CPU app balance=30, copy, and logout revokes both tabs');

  await sleep(Math.max(0, 61000 - (Date.now() - account.started)));
  await page.front();
  await page.goto('/');
  await page.click(landingCTA);
  const again = await login(env, page, false, 30);
  check(account.tenant === again.tenant, 'reauthentication changed the tenant');
  await pathIs(page, '/dashboard');
  await page.click('.av-sidebar nav a[href="/dashboard/runs"]');
  await pathIs(page, '/dashboard/runs');
  const before = page.events.length;
  await page.click('.av-list a[href=' + quote(history) + ']');
  await contains(page, '.av-run-input', product, 'original input in restored history');
  await wait(page, 'document.querySelector(' + quote(result) + ')?.textContent.trim() === ' + quote(output),
    'complete original result in restored history');
  await contains(page, balance, '30', 'history read preserved balance');
  check(!mutations(page.events.slice(before)).some(event => event.pathname.startsWith('/api/runs')),
    'opening saved history submitted a run');
  console.log('PASS default console landing and original input/result after re-login');

  try {
    await report('lost committed template receipt recovers by original key', async () => {
      await page.goto('/dashboard/apps/copywriter?example=1');
      await submit(page, 'E2E 回执丢失合成水杯', true);
      await contains(page, '.av-error', '提交结果待确认', 'lost receipt is shown as unknown', 20000);
      check(page.receiptLoss().dropped === 1, 'fault harness did not drop an actual HTTP 201 receipt');
      await page.click('.av-detail-grid section > button');
      await wait(page, 'document.querySelector(' + quote(result) + ')?.textContent.trim()', 'original lost-receipt result', 45000);
      const receipt = page.receiptLoss();
      check(receipt.submissions === 1 && receipt.matched >= 1,
        'recovery must GET /api/runs/by-idempotency-key with the original key and no second POST');
      await contains(page, balance, '30', 'free CPU recovery keeps balance at 30');
      const wallet = expect(await again.call('GET', '/api/wallet'), 200, 'check ledger after lost receipt');
      check(wallet.balance_points === 30 && wallet.held_points === 0 && wallet.items.filter(item => item.type === 'charge').length === 0,
        'free CPU lost receipt caused unexpected charge or an unreleased hold');
    });
  } finally {
    expect(await again.call('DELETE', '/api/session'), 204, 're-authenticated browser session cleanup');
  }
}

async function main() {
  const args = process.argv.slice(2);
  const workflowsOnly = args[0] === 'workflows';
  const marketOnly = args[0] === 'market';
  if (workflowsOnly || marketOnly) args.shift();
  const [markerFlag, marker, webFlag, webProfile] = args;
  check(markerFlag === '--instance' && (args.length === 2 || (args.length === 4 && webFlag === '--web-profile')),
    'usage: node browser.mjs [workflows|market] --instance MARKER [--web-profile MANAGED_BASENAME]');
  const env = await environment({ needWeb: true, marker: approvedMarker(marker), webProfile });
  check(env.capabilities.public_registration_available, 'browser suite requires open synthetic registration');
  let browser;
  const report = async (name, fn) => {
    try { await fn(); console.log('PASS ' + name); }
    catch (error) { console.error(name); safeFailure(error); }
  };
  try {
    const originPage = await env.call('GET', '/');
    expect(originPage, 200, 'managed Web homepage via HTTPS gateway');
    check(/^text\/html\b/i.test(originPage.headers['content-type'] ?? ''), 'managed Web homepage is not HTML');
    browser = await launch(env);
    const context = await browser.context();
    const page = await context.page();
    try {
      if (workflowsOnly) {
        await offlineWorkflows(env, page, report);
        return;
      }
      const dir = await outputDirectory('visual-');
      console.log('INFO screenshots under tests/e2e/.local/' + dir.split(/[\\/]/).at(-1));
      if (marketOnly) {
        await templatePath(env, page, context, report, dir, true);
        return;
      }
      await report('anonymous download explains internal testing and withholds Windows packages and terms',
        () => anonymousDownload(env, page));
      await report('public landing, keyboard scene switch, no demo writes', () => landing(page, dir));
      await report('reduced motion, pause and real background visibility', () => animation(context));
      await page.front();
      await report('keyboard login modal and visible focus return', () => keyboardDialog(page));
      await report('ordinary browser task and history', () => templatePath(env, page, context, report, dir));
    } finally {
      await context.dispose();
    }
  } finally {
    try {
      if (browser) {
        const traffic = browser.traffic();
        check(traffic.forbidden === 0 && traffic.deniedProxy === 0,
          'browser attempted a forbidden request (CDP ' + traffic.forbidden + ', proxy ' + traffic.deniedProxy + ')');
        console.log('PASS browser observed zero forbidden outbound requests');
      }
    } finally {
      try {
        if (browser) await browser.close();
      } finally {
        await finishAudit(env);
      }
    }
  }
}

await main().catch(safeFailure);
