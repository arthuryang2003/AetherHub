// Run against the isolated email-cookie build documented in README.md.
const assert = require('node:assert/strict');
const {spawn} = require('node:child_process');
const {once} = require('node:events');
const {mkdirSync} = require('node:fs');
const {join} = require('node:path');
const {launch, sleep} = require('./cdp.cjs');
const {workflowRegression, freeDialog, freeReceipt, freeWallet} = require('./workflow-regression.cjs');
const {fixture, accountA, accountB, accountC, ownerEmail, inviteA, inviteB, invitationExpired, cookieName, windowsPath} = require('./v2-fixture.cjs');

const here = join(__dirname, '..', '..');
const dist = '.next-p3-review';
const evidence = join(here, '.next-p3-review-evidence');
const origin = 'http://127.0.0.1:56932';
const dimensions = [[1707, 980, 4], [1440, 900, 3], [1280, 720, 3], [390, 844, 1]];
const app = '/dashboard/apps/copywriter';

const noOverflow = async page => assert.ok(await page.evaluate(
  'document.documentElement.scrollWidth <= innerWidth + 1',
), 'The page must not overflow horizontally');
const urlIs = (page, path) => page.until(`location.pathname === ${JSON.stringify(path)}`, path);
const fill = async (page, selector, value) => {
  await page.focus(selector);
  await page.key('a', 2);
  await page.type(value);
};
const choose = (page, selector, value) => page.evaluate(`(() => {
  const input = document.querySelector(${JSON.stringify(selector)});
  input.value = ${JSON.stringify(value)};
  input.dispatchEvent(new Event('change', {bubbles: true}));
})()`);
const pasteCode = (page, value) => page.evaluate(`(() => {
  const clipboardData = new DataTransfer();
  clipboardData.setData('text/plain', ${JSON.stringify(value)});
  document.querySelector('#av-code').dispatchEvent(new ClipboardEvent('paste', {clipboardData, bubbles: true, cancelable: true}));
})()`);
const enterCode = async (page, email) => {
  await page.until('document.activeElement?.id === "av-email"', 'email field has focus');
  await fill(page, '#av-email', email);
  await page.click('获取验证码');
  await page.until('document.activeElement?.id === "av-code"', 'code field has focus');
  await pasteCode(page, '验证码 ０１２ ３４５');
  await page.until('document.querySelector("#av-code")?.value === "012345"', 'full OTP pasted');
};
const enterInvite = async (page, code) => {
  await fill(page, '#av-invite', code);
};
const signIn = async (page, email, invite) => {
  await enterCode(page, email);
  if (invite) await enterInvite(page, invite);
  await page.click('登录');
  await page.until('!document.querySelector("dialog[open].av-dialog")', 'login closed');
};

async function visual(browser, mock) {
  const context = await browser.context();
  const page = await context.page();
  await page.reduce();
  for (const [width, height, columns] of dimensions) {
    await page.size(width, height);
    await page.goto(origin);
    await page.text('一台电脑，');
    await page.until('document.querySelectorAll("[role=tab]").length === 3', 'three demo tabs');
    assert.ok(await page.evaluate('document.querySelector(".av-demo").getBoundingClientRect().top < innerHeight'), 'demo begins in first viewport');
    assert.equal(await page.evaluate('!!document.querySelector("[aria-label=暂停演示]")'), false);
    if (width === 390) assert.ok(await page.evaluate(`(() => {
      const line = document.querySelector('.av-tagline').firstChild;
      const range = document.createRange();
      const top = index => {range.setStart(line, index); range.setEnd(line, index + 1); return range.getBoundingClientRect().top;};
      return top(line.length - 5) === top(line.length - 1);
    })()`), 'Home tagline has no isolated final word');
    await noOverflow(page);
    await page.shot(join(evidence, `home-${width}x${height}.png`));
    await page.goto(origin + '/dashboard/market');
    await page.text('示例目录卡片 27');
    assert.equal(await page.evaluate('getComputedStyle(document.querySelector(".av-market-grid")).gridTemplateColumns.split(" ").length'), columns);
    await noOverflow(page);
    await page.shot(join(evidence, `market-${width}x${height}.png`));
    await page.goto(origin + app);
    await page.text('登录并填写任务');
    const detail = await page.evaluate('getComputedStyle(document.querySelector(".av-detail-grid")).gridTemplateColumns.split(" ").map(parseFloat)');
    assert.equal(detail.length, width === 390 ? 1 : 2);
    if (width >= 768) assert.ok(Math.abs(detail[0] / detail[1] - 7 / 5) < .02);
    await noOverflow(page);
    await page.shot(join(evidence, `app-${width}x${height}.png`));
  }

  mock.flags.registration = false;
  await page.goto(origin);
  await page.text('一台电脑，');
  await page.focus('#av-scene-0');
  await page.key('ArrowRight');
  await page.until('document.activeElement?.id === "av-scene-1" && document.querySelector("#av-scene-1").ariaSelected === "true"', 'keyboard selected demo');
  await page.key('End');
  await page.until('document.querySelector("#av-scene-2").ariaSelected === "true"', 'End selected assistant demo');
  assert.equal(mock.calls.filter(call => call.method === 'POST').length, 0, 'Viewing demos has no write calls');

  await page.click('登录');
  await page.text('注册暂未开放');
  await page.until('document.activeElement?.id === "av-email"', 'autofocused email');
  for (let i = 0; i < 6; i++) {
    await page.key('Tab');
    assert.ok(await page.evaluate('document.querySelector("dialog[open]").contains(document.activeElement)'), 'Modal retains keyboard focus');
  }
  await page.key('Escape');
  await page.until('!document.querySelector("dialog[open]") && document.activeElement?.innerText === "登录 / 注册"', 'Esc restored opener focus');
  mock.flags.registration = true;
  await page.size(390, 410);
  await page.click('登录');
  await page.until('document.activeElement?.id === "av-email"', 'short mobile viewport email focus');
  assert.ok(await page.evaluate(`(() => {
    const frame = document.querySelector("dialog[open]").getBoundingClientRect();
    return frame.top >= 0 && frame.bottom <= innerHeight;
  })()`));
  await noOverflow(page);
  await page.shot(join(evidence, 'email-mobile-short-viewport.png'));
  await page.key('Escape');
  await page.goto(origin);

  await page.size(1440, 900);
  await page.goto(origin + '/dashboard/market');
  await page.text('示例目录卡片 27');
  await fill(page, 'input[type=search]', '示例目录');
  await choose(page, '.av-market-filter select', 'content');
  await page.until('document.querySelector(".av-market-filter select").value === "content" && document.querySelectorAll(".av-app-card").length === 28', 'applied search and category');
  await page.evaluate('window.scrollTo(0, 800)');
  const position = await page.evaluate('scrollY');
  assert.ok(position > 200);
  assert.ok(await page.evaluate('Math.abs(document.querySelector(".av-market-filter").getBoundingClientRect().top - 64) <= 2'));
  await page.evaluate('document.querySelector(".av-app-card").click()');
  await urlIs(page, '/dashboard/apps/fixture-0');
  await page.text('使用方式');
  await page.click('应用商店');
  await urlIs(page, '/dashboard/market');
  await page.until(`document.querySelector("input[type=search]")?.value === "示例目录" &&
    document.querySelector(".av-market-filter select")?.value === "content" &&
    Math.abs(scrollY - ${position}) < 3`, 'market restores search, category and scroll');

  mock.flags.catalog = 'error';
  await page.goto(origin + '/dashboard/market');
  await page.text('暂时无法加载应用目录');
  mock.flags.catalog = 'empty';
  await page.click('重试');
  await page.text('目录暂时没有上架应用');
  mock.flags.catalog = 'full';
  await page.goto(origin + '/download');
  await page.text('登录查看内测资格');
  await noOverflow(page);
  await page.close();
  console.log('PASS visual: four viewports, 4/3/3/1 market, 7:5 detail, keyboard, reduced motion, market restore, empty/error');
}

async function animation(browser) {
  const context = await browser.context();
  const page = await context.page();
  await page.size(1280, 720);
  await page.cdp('Page.addScriptToEvaluateOnNewDocument', {source: `{
    window.fixtureDraws = 0;
    const later = window.setTimeout.bind(window);
    window.setTimeout = (action, delay, ...args) => later(action, delay === 10000 ? 700 : delay, ...args);
    const clear = CanvasRenderingContext2D.prototype.clearRect;
    CanvasRenderingContext2D.prototype.clearRect = function (...args) {
      if (this.canvas.classList.contains('av-aurora')) window.fixtureDraws++;
      return clear.apply(this, args);
    };
  }`});
  await page.goto(origin);
  await page.until('fixtureDraws > 4', 'aurora animates');
  await page.until('document.querySelector("#av-scene-1")?.ariaSelected === "true"', 'demo advances automatically');
  await page.click('暂停演示');
  await page.until('!!document.querySelector("[aria-label=继续演示]")', 'pause toggle');
  const scene = await page.evaluate('document.querySelector("[role=tab][aria-selected=true]").id');
  await sleep(850);
  assert.equal(await page.evaluate('document.querySelector("[role=tab][aria-selected=true]").id'), scene);
  const count = await page.evaluate(`(() => {
    const before = fixtureDraws;
    Object.defineProperty(document, "hidden", {configurable: true, value: true});
    document.dispatchEvent(new Event("visibilitychange"));
    return before;
  })()`);
  await page.until('!document.querySelector("[aria-label=继续演示]")', 'hidden-page motion stopped');
  await sleep(400);
  assert.equal(await page.evaluate('fixtureDraws'), count);
  await page.close();
  console.log('PASS animation: active frames, pause toggle and no repeated drawing on simulated visibility change');
}

async function workflows(browser, mock) {
  const context = await browser.context();
  const page = await context.page();
  await page.cdp('Page.addScriptToEvaluateOnNewDocument', {source: `Object.defineProperty(navigator, 'clipboard', {
    value: {writeText: async text => { window.fixtureClipboard = text; }}
  });`});
  await page.size(1440, 900);
  await page.bringToFront();
  await page.goto(origin);
  await page.until('document.querySelector(".av-aurora")?.width >= 1440', 'interactive home is ready');
  mock.flags.startStatus = 429;
  await page.click('登录');
  await page.until('document.activeElement?.id === "av-email"', 'email focus');
  await page.text('内测期间，新用户注册需要邀请码。已有账号直接登录。');
  await fill(page, '#av-email', accountA);
  await page.click('获取验证码');
  await page.text('验证码请求太频繁');
  mock.flags.startStatus = 503;
  await page.until('!document.querySelector("dialog form > button")?.disabled', 'rate limit countdown finished');
  await page.click('获取验证码');
  await page.text('邮件服务暂时不可用');
  mock.flags.startStatus = 202;
  mock.flags.delivery = 'unknown';
  await page.click('获取验证码');
  await page.text('发信状态待确认');
  await page.until('document.activeElement?.id === "av-code"', 'code focused');
  await pasteCode(page, '999999');
  await page.click('登录');
  await page.text('验证码不正确');
  await page.focus('#av-code');
  await pasteCode(page, '登录验证码：０１２ ３４５');
  const attempts = () => mock.calls.filter(call => call.path === '/api/auth/email/verify').length;
  const count = attempts();
  await sleep(150);
  assert.equal(attempts(), count, 'Pasting the sixth digit needs explicit submission');
  await page.click('登录');
  await page.text('首次注册需要邀请码，请填写后继续');
  await page.until('document.activeElement?.id === "av-invite" && document.querySelector("#av-code").value === "012345"', 'missing invitation preserves OTP and focuses invitation');
  await page.size(390, 844);
  await noOverflow(page);
  await page.shot(join(evidence, 'email-invitation-390x844.png'));
  await page.size(1440, 900);
  await enterInvite(page, invitationExpired);
  await page.click('登录');
  await page.text('邀请码无效、已过期或已使用');
  await page.until('document.activeElement?.id === "av-invite" && document.querySelector("#av-code").value === "012345"', 'invalid invitation preserves OTP');
  await enterInvite(page, inviteA);
  mock.flags.inviteRateLimit = true;
  await page.click('登录');
  await page.text('尝试次数太多');
  mock.flags.inviteRateLimit = false;
  await page.until('!document.querySelector("dialog form > .av-primary").disabled', 'invitation retries wait for Retry-After');
  await page.click('登录');
  await urlIs(page, '/dashboard');
  await page.text('今天想完成什么？交给');
  await page.text('30.00 积分');
  await page.until('document.querySelector("[aria-label=选择模型或应用]")?.options.length > 2', 'new task catalog');
  const cookie = (await context.cookies()).find(item => item.name === cookieName);
  assert.ok(cookie?.httpOnly && cookie.secure && cookie.sameSite === 'Lax' && cookie.path === '/');
  assert.equal(await page.evaluate('document.cookie.includes("__Host-aetherhub_session")'), false);
  await page.until('!document.querySelector("dialog[open]")', 'login completed');
  const width = await page.evaluate('document.querySelector(".av-composer").getBoundingClientRect().x');
  await page.click('收起侧栏');
  assert.ok(await page.evaluate(`document.querySelector(".av-composer").getBoundingClientRect().x < ${width - 80}`));
  await page.click('展开侧栏');
  for (const [w, h] of dimensions) {
    await page.size(w, h);
    await noOverflow(page);
    await page.shot(join(evidence, `new-task-${w}x${h}.png`));
  }
  await page.size(1440, 900);

  const query = 'textarea[aria-label="描述你的任务"]';
  await fill(page, query, '隔离测试中的任务意图');
  mock.flags.recommendation = 'error';
  await page.click('帮我推荐');
  await page.text('推荐暂时不可用');
  assert.equal(await page.evaluate(`document.querySelector(${JSON.stringify(query)}).value`), '隔离测试中的任务意图');
  mock.flags.recommendation = 'none';
  await page.click('帮我推荐');
  await page.text('没有匹配的应用');
  mock.flags.recommendation = 'exact';
  await page.click('帮我推荐');
  await urlIs(page, '/dashboard/apps/livetalking');
  await page.until('document.querySelector("#livestage-script")?.value === "合成推荐台词"', 'public livetalking prefill');
  await fill(page, '#livestage-script', '账号 A 的私有台词');
  await page.click('查看节点与安装条件');
  await urlIs(page, '/dashboard/devices');
  await page.text('当前账户没有已绑定节点');
  await page.evaluate('history.back()');
  await urlIs(page, '/dashboard/apps/livetalking');
  await page.until('document.querySelector("#livestage-script")?.value === "账号 A 的私有台词"', 'device route preserves script');
  await page.click('新任务');
  await urlIs(page, '/dashboard');
  await page.until('document.querySelector("[aria-label=选择模型或应用]")?.options.length > 2', 'task catalog');
  mock.flags.recommendation = 'choices';
  await page.click('帮我推荐');
  await page.text('适合准备商品文案');
  await page.evaluate('[...document.querySelectorAll(".av-candidates button")][1].click()');
  await urlIs(page, app);
  const product = '.av-fields label:nth-child(2) textarea';
  await page.until(`document.querySelector(${JSON.stringify(product)})?.value === "预填的测试商品"`, 'copywriter prefill');
  assert.equal(mock.calls.filter(call => call.method === 'POST' && call.path === '/api/runs').length, 0);
  await fill(page, product, '账号 A 的私有水杯');
  await freeDialog(page, '确认生成商品文案');
  const wallet = await freeWallet(page);
  await page.key('Escape');
  await page.until('!document.querySelector("dialog[open]")', 'run confirmation cancelled');
  assert.equal(mock.calls.filter(call => call.method === 'POST' && call.path === '/api/runs').length, 0);
  await freeDialog(page, '确认生成商品文案');
  mock.flags.submission = 'lost';
  mock.flags.lookupMisses = 1;
  await page.click('确认生成');
  await page.text('提交结果待确认');
  await page.click('查询本次任务');
  await page.text('暂未找到本次任务');
  await page.click('查询本次任务');
  await page.text('合成模板结果 · 账号 A 的私有水杯');
  await freeReceipt(page, wallet, 'copywriter', {recovered: true});
  await page.text('30.00 积分');
  await page.click('复制结果');
  await page.text('已复制结果');
  assert.equal(await page.evaluate('fixtureClipboard'), '合成模板结果 · 账号 A 的私有水杯');
  const submitted = mock.calls.filter(call => call.method === 'POST' && call.path === '/api/runs');
  assert.equal(submitted.length, 1);
  assert.equal(mock.calls.filter(call => call.path === '/api/runs/by-idempotency-key' &&
    call.key === submitted[0].key && call.method === 'GET').length, 2);
  await page.shot(join(evidence, 'copywriter-confirmed-free.png'));
  await page.click('查看运行记录');
  await page.text('原始输入');
  await page.text('账号 A 的私有水杯');
  const historyPath = await page.evaluate('location.pathname');
  await page.click('运行记录');
  await urlIs(page, '/dashboard/runs');
  await page.click('加载更多');
  await page.until('document.querySelector(".av-list a[href$=run_fixture_paginated]") && !document.querySelector(".av-list > button")', 'null terminates history');
  mock.flags.terminalCursor = undefined;
  await page.goto(origin + '/dashboard/runs');
  await page.click('加载更多');
  await page.until('document.querySelector(".av-list a[href$=run_fixture_paginated]") && !document.querySelector(".av-list > button")', 'missing cursor terminates history');

  await page.click('我的应用');
  await page.text('商品文案');
  await page.until('!!document.querySelector(".av-page .av-app-card")', 'private instance exists');
  await page.evaluate('document.querySelector(".av-page .av-app-card").click()');
  await page.until(`document.querySelector(${JSON.stringify(product)})?.value === "账号 A 的私有水杯"`, 'instance inputs restored');
  mock.flags.submission = 'failed';
  await freeDialog(page, '确认生成商品文案');
  await page.click('确认生成');
  await page.text('生成失败。可编辑输入后重新确认');
  await freeReceipt(page, wallet, 'copywriter', {status: 'FAILED'});
  await page.text('30.00 积分');
  await page.click('设置与账户');
  await page.click('积分与账单');
  await urlIs(page, '/dashboard/wallet');
  await page.until('document.querySelector(".points-wallet-table tbody td")?.textContent === "发放 / 兑换"', 'initial grant in wallet');
  assert.deepEqual(await page.evaluate('[...document.querySelectorAll(".points-wallet-balances dd")].map(el => el.textContent)'),
    ['30.00 积分', '0.00 积分', '30.00 积分']);
  assert.equal(await page.evaluate('document.querySelectorAll(".points-wallet-table tbody tr").length'), 1);
  assert.ok(!await page.evaluate('document.body.innerText.includes("签发邀请码")'));
  await freeWallet(page, wallet);
  await page.click('模型服务');
  await urlIs(page, '/dashboard/models');
  await page.text('当前范围没有已保存的服务');

  const second = await context.page();
  await second.size(390, 844);
  await second.goto(origin + historyPath);
  await second.text('账号 A 的私有水杯');
  await noOverflow(second);
  await second.click('打开导航');
  await second.until('!!document.querySelector("dialog.av-mobile-nav[open]")', 'mobile nav opens');
  await second.key('Escape');
  await second.until('!document.querySelector("dialog.av-mobile-nav[open]")', 'mobile nav Escape');
  await second.goto(origin + '/dashboard');
  await second.until('document.querySelector(".av-new h1")?.textContent.includes("今天想完成什么？交给")', 'mobile task heading across lines');
  await noOverflow(second);
  await second.shot(join(evidence, 'new-task-390x844.png'));
  await second.close();
  await page.bringToFront();
  await page.click('账户设置');
  await page.text('夹具账号 A');
  await page.click('退出登录');
  await urlIs(page, '/');
  await page.goto(origin + '/?node=pair');
  await page.text('登录后授权');
  await page.click('登录后授权');
  mock.flags.delivery = 'accepted';
  await signIn(page, accountA);
  await page.until('location.search === "?node=pair" && !!document.querySelector("input[placeholder=XXXXX-XXXXX]")', 'pairing login returns to same flow');
  await page.goto(origin + historyPath);
  await page.text('账号 A 的私有水杯');
  const otherTab = await context.page();
  await otherTab.goto(origin + historyPath);
  await otherTab.text('账号 A 的私有水杯');
  await page.bringToFront();
  await page.click('设置与账户');
  await page.click('账户设置');
  await page.click('切换账号');
  await signIn(page, accountB, inviteB);
  await page.text('夹具账号 B');
  await otherTab.gone('账号 A 的私有水杯');
  await otherTab.bringToFront();
  await otherTab.text('无法读取该任务');
  await otherTab.close();
  await page.bringToFront();
  await page.click('运行记录');
  await page.text('还没有任务');
  await page.click('我的应用');
  await page.text('还没有使用过的应用');
  await page.goto(origin + '/dashboard/apps/livetalking');
  await page.until('!!document.querySelector("#livestage-script")', 'digital human available');
  assert.equal(await page.evaluate('document.querySelector("#livestage-script").value'), '');
  await page.goto(origin + '/dashboard/chat/gpt');
  await page.text('开启临时聊天');
  assert.ok(mock.calls.some(call => call.path === '/api/chat/primary-device' && call.method === 'GET'));
  assert.ok(!mock.calls.some(call => call.path.startsWith('/api/chat/') && call.path !== '/api/chat/primary-device'));
  assert.ok(!mock.calls.some(call => call.authorized));
  assert.ok(mock.calls.some(call => call.method === 'POST' && call.path === '/api/session/refresh'));
  await page.close();
  console.log('PASS workflows: email errors and OTP, Cookie renewal and shared tabs, approved redirects, scoped drafts, recommendation, confirmation, lost response, history, balance, account isolation');
}

async function downloads(browser, mock) {
  mock.flags.package = 'base';
  const context = await browser.context();
  const page = await context.page();
  await page.reduce();
  for (const [width, height] of dimensions) {
    await page.size(width, height);
    await page.goto(origin + '/download');
    await page.text('登录查看内测资格');
    await noOverflow(page);
    assert.ok(!await page.evaluate('document.body.innerText.includes("2.0.3") || document.body.innerText.includes("SHA-256")'));
    await page.shot(join(evidence, `download-guest-${width}x${height}.png`));
  }
  assert.ok(!mock.calls.some(call => call.path.startsWith(windowsPath) || call.path === '/api/node/downloads'));
  await page.size(1280, 720);
  // Reopen at desktop size after the four responsive previews. Otherwise a
  // mobile layout shift can move the sign-in button during the pointer click.
  await page.bringToFront();
  await page.goto(origin + '/download');
  await page.text('登录查看内测资格');
  await page.evaluate('document.fonts.ready.then(() => true)');
  await page.until('innerWidth === 1280 && !!document.querySelector(".av-site-actions button")', 'desktop login ready');
  await page.click('登录查看内测资格');
  await signIn(page, ownerEmail);
  await urlIs(page, '/download');
  await page.text('当前账号暂无可下载');
  assert.equal(await page.evaluate(`fetch(${JSON.stringify(windowsPath + '/terms')}).then(response => response.status)`), 404);
  await page.goto(origin + '/dashboard/wallet');
  await page.text('尚未添加其他管理员');
  await fill(page, 'input[type=email]', accountA);
  await page.click('添加管理员');
  await page.click('取消');
  assert.ok(!mock.calls.some(c => c.path === '/api/owner/email-admins' && c.method === 'POST'));
  await page.click('添加管理员');
  await page.evaluate('document.querySelector("#email-admin-title").scrollIntoView({block:"center",behavior:"instant"})');
  await page.shot(join(evidence, 'email-admin-confirm-1280.png'));
  await page.click('确认添加');
  await page.text('已添加管理员');
  await page.until('!!document.querySelector(".email-admin-row")', 'admin list refreshed');
  await page.size(390, 844);
  await noOverflow(page);
  await page.evaluate('document.querySelector("#email-admin-title").scrollIntoView({block:"start",behavior:"instant"})');
  await page.shot(join(evidence, 'email-admin-390.png'));
  await page.click('移除权限');
  await page.click('确认移除');
  await page.text('已移除管理权限');
  await page.text('尚未添加其他管理员');
  assert.equal(mock.calls.filter(c => c.path === '/api/owner/email-admins' && c.method === 'POST').length, 2);
  await page.size(1280, 720);
  await page.click('签发邀请码');
  await page.text('新邀请码');
  const issued = await page.evaluate('document.body.innerText.match(/inv_[a-f0-9]{48}/)?.[0]');
  assert.ok(issued);
  assert.ok(mock.calls.some(call => call.path === '/api/owner/invites' && call.method === 'POST'));

  const member = await (await browser.context()).page();
  await member.reduce();
  // Check the browser save handoff without writing or opening a fixture EXE.
  await member.cdp('Page.addScriptToEvaluateOnNewDocument', {source: `{
    window.fixtureFiles = [];
    const click = HTMLAnchorElement.prototype.click;
    const blobs = new Map();
    const create = URL.createObjectURL.bind(URL);
    URL.createObjectURL = blob => {const url = create(blob); blobs.set(url, blob); return url;};
    HTMLAnchorElement.prototype.click = function () {
      if (!this.download || !this.href.startsWith('blob:')) return click.call(this);
      window.fixtureFiles.push({name: this.download, size: blobs.get(this.href).size});
    };
  }`});
  await member.size(1280, 720);
  await member.goto(origin + '/download');
  await member.click('登录查看内测资格');
  await signIn(member, accountA, issued); // An existing account must not consume this fresh invitation.
  await urlIs(member, '/download');
  await member.text('下载 Windows 客户端');
  await member.text('Windows x64 · 基础版 · 内测 · v2.0.3 · 8.0 KiB');
  await member.text('已签名内测包');
  assert.equal(await member.evaluate(`fetch(${JSON.stringify(windowsPath)}).then(response => response.status)`), 403);
  assert.ok(await member.evaluate('document.querySelector(".av-download-entry button").getBoundingClientRect().bottom < innerHeight'));
  for (const [width, height] of dimensions) {
    await member.size(width, height);
    await noOverflow(member);
    assert.equal(await member.evaluate('getComputedStyle(document.querySelector(".av-download-hero")).gridTemplateColumns.split(" ").length'), width > 767 ? 2 : 1);
    await member.shot(join(evidence, `download-base-${width}x${height}.png`));
  }
  await member.size(1280, 720);
  await member.click('安装包技术详情');
  await member.text('16 MiB');
  await member.click('安装包技术详情');
  await member.click('下载 Windows 客户端');
  await member.text('合成内测协议');
  assert.ok(await member.evaluate('document.querySelector(".av-windows-terms .av-primary").disabled'));
  for (let i = 0; i < 7; i++) {
    await member.key('Tab');
    assert.ok(await member.evaluate('document.querySelector("dialog[open]").contains(document.activeElement)'));
  }
  await member.key('Escape');
  await member.until('!document.querySelector("dialog[open]") && document.activeElement === document.querySelector(".av-download-release > button")', 'terms escape restores focus');
  assert.ok(!mock.calls.some(call => call.path === `${windowsPath}/consent`));

  mock.flags.wrongTerms = true;
  await member.click('下载 Windows 客户端');
  await member.text('协议校验失败');
  await member.key('Escape');
  mock.flags.wrongTerms = false;
  mock.flags.package = 'cuda';
  await member.goto(origin + '/download');
  await member.text('Windows x64 · CUDA 版 · 内测');
  await member.text('已签名内测包');
  mock.flags.package = 'cuda-unsigned-test';
  await member.goto(origin + '/download');
  await member.text('CUDA 版 · 未签名 · 内测');
  await member.text('勿关闭系统保护');
  await member.size(390, 844);
  await member.click('下载 Windows 客户端');
  await member.text('合成内测协议');
  await noOverflow(member);
  await member.shot(join(evidence, 'download-terms-390x844.png'));
  await member.size(1280, 720);
  await member.focus('.av-windows-terms input:first-of-type');
  await member.key(' ');
  await member.until('document.querySelector(".av-windows-terms input").checked', 'terms accepted');
  assert.ok(await member.evaluate('document.querySelector(".av-windows-terms .av-primary").disabled'), 'unsigned risk is a separate checkbox');
  await member.focus('.av-windows-terms label:last-of-type input');
  await member.key(' ');
  mock.flags.wrongHash = true;
  await member.click('同意并下载');
  await member.text('正在接收安装包 · 25%');
  await member.shot(join(evidence, 'download-real-byte-progress.png'));
  await member.text('安装包校验失败，文件没有保存');
  assert.deepEqual(await member.evaluate('fixtureFiles'), []);
  await member.shot(join(evidence, 'download-hash-error.png'));
  mock.flags.wrongHash = false;
  await member.click('重新审核并下载');
  await member.text('合成内测协议');
  await member.evaluate('document.querySelectorAll(".av-windows-terms input").forEach(input => input.click())');
  await member.click('同意并下载');
  await member.text('安装包已校验，请在浏览器下载记录中打开安装程序');
  assert.deepEqual(await member.evaluate('fixtureFiles'), [{name: 'aether-node-windows-amd64-cuda-unsigned-test.exe', size: 8192}]);
  assert.ok(!await member.evaluate('document.body.innerText.includes("安装成功")'));
  await member.shot(join(evidence, 'download-verified.png'));

  await member.click('到网页核对并授权');
  await member.until('location.search === "?node=pair" && !document.querySelector("input[placeholder=XXXXX-XXXXX]")?.disabled', 'pairing is available');
  await fill(member, 'input[placeholder=XXXXX-XXXXX]', 'ABCDE-FGHJK');
  await member.click('核对设备');
  await member.text('合成配对电脑');
  await member.evaluate('document.querySelector(".node-confirm input").click()');
  await member.click('明确授权此节点');
  await member.text('已批准');
  await member.goto(origin + '/dashboard/devices');
  await member.text('合成主机');
  await member.text('1 台设备 · 1 台在线');
  await member.text('设备已报告聊天存储能力');
  await member.text('节点未报告 LiveTalking 所需的 CUDA');
  assert.equal(await member.evaluate('document.querySelector(".node-manage").firstElementChild.getAttribute("aria-labelledby")'), 'node-managed-title');
  assert.ok(await member.evaluate('document.querySelector(".node-manage").getBoundingClientRect().top < document.querySelector(".av-download-center").getBoundingClientRect().top'));
  await member.text('本地 CPU 任务 · 文本摘要');
  await member.text('还没有本地任务');
  const taskRequests = mock.calls.filter(call => call.path === '/api/nodes/node_fixture/tasks');
  assert.ok(taskRequests.length > 0 && taskRequests.every(call => call.method === 'GET'), 'visible task panel reads status without assigning work');
  for (const [width, height] of dimensions) {
    await member.size(width, height);
    await member.evaluate('window.scrollTo({top: 0, behavior: "instant"})');
    await noOverflow(member);
    assert.ok(await member.evaluate('document.querySelector(".node-manage").getBoundingClientRect().top < innerHeight'), 'device management is in the first viewport');
    await member.shot(join(evidence, `devices-${width}x${height}.png`));
  }
  mock.flags.device = false;
  mock.flags.downloadError = true;
  await member.goto(origin + '/download');
  await member.text('暂时无法检查内测资格和版本');
  mock.flags.downloadError = false;
  mock.flags.package = 'none';
  await member.click('重试');
  await member.text('当前账号暂无可下载');
  await member.shot(join(evidence, 'download-empty.png'));
  await member.close();

  const newcomer = await (await browser.context()).page();
  await newcomer.size(1280, 720);
  await newcomer.goto(origin + '/download');
  await newcomer.click('登录查看内测资格');
  await enterCode(newcomer, accountC);
  await enterInvite(newcomer, inviteA);
  await newcomer.click('登录');
  await newcomer.text('邀请码无效、已过期或已使用');
  await enterInvite(newcomer, issued);
  await newcomer.click('登录');
  await newcomer.text('当前账号暂无可下载');
  await newcomer.goto(origin + '/dashboard/wallet');
  await newcomer.text('30.00 积分');
  await newcomer.text('尚未连接设备');
  assert.ok(!await newcomer.evaluate('document.body.innerText.includes("签发邀请码")'));
  assert.ok(mock.calls.filter(call => call.path.startsWith('/api/auth/email') || call.path.startsWith(windowsPath)).every(call => !call.query));
  mock.flags.recommendation = 'offline';
  mock.flags.submission = 'success';
  await workflowRegression(newcomer, origin, evidence, 'fixture');
  await newcomer.close();
  await page.close();
  console.log('PASS internal test: admin issuance, invitation retry/reuse, guest gating, 4 viewports, signed and unsigned versions, pair flow, terms keyboard/consent, streamed progress, hash rejection and verified installer handoff');
  console.log('PASS workflow regression: 120/121 code points, empty source, long CSV, preserved source lines, recommendation draft merge, free confirmation, receipts, unchanged wallet and history');
}

async function main() {
  mkdirSync(evidence, {recursive: true});
  const mock = fixture();
  await new Promise((resolve, reject) => mock.server.listen(56931, '127.0.0.1', resolve).once('error', reject));
  const next = spawn(process.execPath, [require.resolve('next/dist/bin/next'), 'start', '-H', '127.0.0.1', '-p', '56932'], {
    cwd: here, stdio: 'inherit', env: {...process.env, NEXT_TELEMETRY_DISABLED: '1', AETHER_WEB_DIST_DIR: dist, NEXT_PUBLIC_AUTH_MODE: 'email-cookie'},
  });
  let browser;
  try {
    for (let i = 0; ; i++) {
      const ready = await fetch(origin, {signal: AbortSignal.timeout(1000)}).then(response => response.ok, () => false);
      if (ready) break;
      if (i === 80 || next.exitCode !== null) throw new Error('Isolated Next.js build did not start');
      await sleep(150);
    }
    browser = await launch(evidence, ['--proxy-server=http://127.0.0.1:1', '--disable-quic']);
    if (process.argv.includes('--invite-entry')) {
      const page = await (await browser.context()).page();
      await page.size(390, 844);
      await page.goto(origin);
      await page.click('登录 / 注册');
      await page.until('document.activeElement?.id === "av-email" && document.querySelector("#av-invite")?.getBoundingClientRect().width > 0', 'invitation visible before requesting OTP');
      await noOverflow(page);
      await page.shot(join(evidence, 'invite-entry.png'));
      await fill(page, '#av-email', accountA);
      await enterInvite(page, invitationExpired);
      await page.click('获取验证码');
      await page.text('邀请码无效、已过期或已使用');
      await page.until('document.activeElement?.id === "av-invite" && !document.querySelector("#av-code")', 'invalid invitation stays on first step');
      await enterInvite(page, inviteA);
      await page.click('获取验证码');
      await page.until('document.activeElement?.id === "av-code"', 'code focused');
      assert.equal(mock.calls.filter(c => c.path === '/api/auth/email/start' && c.includesInvite).length, 2);
      assert.equal(await page.evaluate('document.querySelector("#av-invite").value'), inviteA);
      await pasteCode(page, '012345');
      await page.click('登录');
      await urlIs(page, '/dashboard');
      assert.ok(mock.calls.some(c => c.path === '/api/auth/email/verify' && c.includesInvite));
      console.log('PASS invitation on first step, invalid invite retry and registration');
    } else if (process.argv.includes('--free-cpu')) {
      const page = await (await browser.context()).page();
      await page.size(1440, 900);
      await page.goto(origin + '/download');
      await page.click('登录查看内测资格');
      await signIn(page, accountC, inviteB);
      mock.flags.recommendation = 'offline';
      await workflowRegression(page, origin, evidence, 'fixture');
      const before = await freeWallet(page);
      for (const mode of ['lost', 'failed']) {
        await page.goto(origin + '/dashboard/apps/copywriter');
        await fill(page, 'textarea[name=product]', '合成水杯');
        const offset = mock.calls.length;
        mock.flags.submission = mode;
        mock.flags.lookupMisses = 1;
        await freeDialog(page, '确认生成商品文案');
        await page.click('确认生成');
        if (mode === 'lost') {
          await page.text('提交结果待确认');
          await page.click('查询本次任务');
          await page.text('暂未找到本次任务');
          await page.click('查询本次任务');
          await page.text('合成模板结果 · 合成水杯');
          await freeReceipt(page, before, 'copywriter', {recovered: true});
        } else {
          await page.text('生成失败。可编辑输入后重新确认');
          await freeReceipt(page, before, 'copywriter', {status: 'FAILED'});
        }
        const writes = mock.calls.slice(offset).filter(c => c.path === '/api/runs' && c.method === 'POST');
        assert.equal(writes.length, 1);
        const reads = mock.calls.slice(offset).filter(c => c.path === '/api/runs/by-idempotency-key');
        assert.equal(reads.length, mode === 'lost' ? 2 : 0);
        assert.ok(reads.every(c => c.method === 'GET' && c.key === writes[0].key));
      }
      await page.close();
    } else {
      await visual(browser, mock);
      await animation(browser);
      await workflows(browser, mock);
      await downloads(browser, mock);
    }
    assert.deepEqual(mock.problems, []);
    console.log(`PASS mock contract checks. Screenshots are in ${evidence}`);
  } finally {
    if (browser) await browser.close();
    if (next.exitCode === null) {
      const exited = once(next, 'exit');
      next.kill();
      await exited;
    }
    mock.server.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
