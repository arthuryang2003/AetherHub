// Isolated strict-contract fixture verification for AetherHub 2.0 Web V2.
// Mirrors Core model_billing_store.go admission/settlement and chat-history-v1 24 KiB storage.
// Distinguishes local fixture verification from real cross-end / real provider integration.
const assert = require('node:assert/strict');
const {createServer} = require('node:http');
const {spawn} = require('node:child_process');
const {once} = require('node:events');
const {mkdirSync} = require('node:fs');
const {join} = require('node:path');
const {launch, sleep} = require('./cdp.cjs');

const here = join(__dirname, '..', '..');
const dist = process.env.AETHER_WEB_DIST_DIR || '.next-v2-verify';
const evidence = join(here, 'test', 'evidence', 'v2-batch');
const apiPort = 56941;
const webPort = 56942;
const origin = `http://127.0.0.1:${webPort}`;
const viewports = [[1707, 980], [1440, 900], [1280, 720], [390, 844]];
const cookieName = '__Host-aetherhub_session';

function modelTokenCharge(pricing, inputTokens, outputTokens) {
  return Math.ceil((inputTokens * pricing.input_minor_per_1k + outputTokens * pricing.output_minor_per_1k) / 1000);
}

function billedModelOutputCap(messages, pricing, maxChargeMinor, maxOutput = 4096) {
  let estimate = 64;
  for (const msg of messages) estimate += Buffer.byteLength(msg.content, 'utf8') + 16;
  if (modelTokenCharge(pricing, estimate, 1) > maxChargeMinor) return {ok: false, minRequired: modelTokenCharge(pricing, estimate, 1)};
  const remaining = maxChargeMinor * 1000 - estimate * pricing.input_minor_per_1k;
  return {ok: true, maxOutput: Math.min(maxOutput, Math.floor(remaining / pricing.output_minor_per_1k))};
}

function createMockCore() {
  const calls = [];
  const sessions = new Map();
  const authorizations = new Map();
  const conversations = new Map(); // id -> {id, assistant, title, version, created_at, updated_at, messages: []}
  let seq = 0;
  let balanceMinor = 3000;
  let registrationOpen = true;
  let primaryBound = true;
  let historyMaxBytes = 24576; // 24 KiB default; can be lowered to 16384 to simulate an old node
  const sidPersonal = `ms_${'1'.repeat(48)}`;
  const midPersonal = `mm_${'1'.repeat(48)}`;
  const sidPlatform = `ms_${'2'.repeat(48)}`;
  const midPlatform = `mm_${'2'.repeat(48)}`;
  const sidPlatformHops = `ms_${'3'.repeat(48)}`;
  const midPlatformHops = `mm_${'3'.repeat(48)}`;
  const sidPlatformGemini = `ms_${'4'.repeat(48)}`;
  const midPlatformGemini = `mm_${'4'.repeat(48)}`;
  const nodeId = `node_${'a'.repeat(48)}`;
  const stamp = () => new Date().toISOString();
  const expires = () => new Date(Date.now() + 5 * 86400000).toISOString();
  const platformPricing = {price_version: 1, unit: 'point_minor', input_minor_per_1k: 100, output_minor_per_1k: 300};
  const platformQuota = {daily_request_limit: 20, daily_budget_minor: 5000};
  const sessionPayload = () => ({
    tenant_id: 'tenant_fixture_v2',
    display_name: '夹具测试用户',
    balance_points: Math.floor(balanceMinor / 100),
    available_points: Math.floor(balanceMinor / 100),
    precision: {unit: 'point_minor', scale: 100, balance_minor: balanceMinor, available_minor: balanceMinor, held_minor: 0},
    unit: 'points',
    demo: false,
    expires_at: expires(),
  });
  const catalog = [
    {id: 'copywriter', name: '商品文案', description: '为商品整理卖点和上架文案。', kind: 'copy', category: 'content', version: '1', permissions: [], minimum_budget_points: 0, platform_fee_points: 0, copy_fee_points: 0, price_cents_per_minute: 0},
    {id: 'csv-insights', name: 'CSV 数据洞察', description: '统计 CSV 列合计与均值。', kind: 'offline', category: 'analytics', version: '1', permissions: [], minimum_budget_points: 0, platform_fee_points: 0, copy_fee_points: 0, price_cents_per_minute: 0},
    {id: 'knowledge-digest', name: '知识检索摘要', description: '按原文片段和行号返回答案。', kind: 'offline', category: 'knowledge', version: '1', permissions: [], minimum_budget_points: 0, platform_fee_points: 0, copy_fee_points: 0, price_cents_per_minute: 0},
  ];
  const tasks = [
    {id: 'nt_fixture_001', node_id: nodeId, kind: 'cpu-summary-v1', status: 'SUCCEEDED', created_at: stamp(), expires_at: expires(), result: {summary: '本机 CPU 文本摘要回执：核心链路已跑通。'}},
  ];
  let inferCount = 0;
  let recentRun;


  // Real >16 KiB and <=24 KiB Chinese reply (~18.2 KiB UTF-8 bytes)
  const longChinese18k = '### 长回复测试（超过 16 KiB 且不超过 24 KiB 的中文回复）\n\n' +
    Array.from({length: 120}, (_, i) => `- 第 ${String(i + 1).padStart(3, '0')} 条要点：支持 **多轮上下文**、中文长回复完整落盘到主电脑与续问，支持 \`Enter\` 发送与 \`Shift+Enter\` 换行。`).join('\n') +
    '\n\n```ts\nexport const ready24k = true;\n```';
  const longBytes = Buffer.byteLength(longChinese18k, 'utf8');
  assert.ok(longBytes > 16384 && longBytes <= 24576, `fixture long Chinese reply must be in (16384, 24576], got ${longBytes}`);

  const server = createServer(async (req, res) => {
    const url = new URL(req.url, `http://127.0.0.1:${apiPort}`);
    const path = url.pathname;
    const method = req.method;
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const raw = Buffer.concat(chunks).toString('utf8');
    const data = raw ? JSON.parse(raw) : undefined;
    calls.push({method, path, data, key: req.headers['idempotency-key'], primary: req.headers['x-chat-primary-device']});

    const answer = (status, body, headers = {}) => {
      res.writeHead(status, {'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...headers});
      res.end(body === undefined ? undefined : JSON.stringify(body));
    };

    if (path === '/api/capabilities') {
      return answer(200, {
        auth_mode: 'email-cookie',
        demo_accounts_enabled: false,
        registration_available: false,
        public_registration_available: registrationOpen,
        invite_required: true,
        owned_gpu_available: false,
      });
    }
    if (path === '/api/apps') return answer(200, {items: catalog});
    if (path.startsWith('/api/apps/')) {
      const app = catalog.find(item => path.endsWith('/' + item.id));
      return app ? answer(200, app) : answer(404, {error: {code: 'not_found', message: 'not_found'}});
    }
    if (path === '/api/auth/email/start') {
      return answer(202, {challenge_id: `ech_${(++seq).toString(16).padStart(48, '0')}`, expires_in: 600, resend_after: 60, delivery: 'accepted'});
    }
    if (path === '/api/auth/email/verify') {
      if (data.email === 'new@example.test' && !data.invite_code) {
        return answer(400, {error: {code: 'invite_required', message: 'invite required'}});
      }
      const token = `tok_${++seq}`;
      sessions.set(token, true);
      return answer(200, {...sessionPayload(), new_account: data.email === 'new@example.test'}, {
        'Set-Cookie': `${cookieName}=${token}; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=604800`,
      });
    }
    if (path === '/api/session' && method === 'DELETE') {
      return answer(204, undefined, {'Set-Cookie': `${cookieName}=; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=0`});
    }
    const token = req.headers.cookie?.match(new RegExp(`(?:^|; )${cookieName}=([^;]+)`))?.[1];
    if (!token || !sessions.has(token)) {
      return answer(401, {error: {code: 'unauthenticated', message: 'unauthenticated'}});
    }
    if (path === '/api/session' || path === '/api/session/refresh') return answer(200, sessionPayload());
    if (path === '/api/chat/primary-device') {
      return answer(200, primaryBound ? {node_id: nodeId, status: 'available'} : {node_id: null, status: 'unbound'}, {'X-Chat-Primary-Device': 'required'});
    }
    if (path === '/api/chat/conversations' || path.startsWith('/api/chat/conversations/')) {
      if (!primaryBound) return answer(409, {error: {code: 'chat_primary_required', message: 'Primary device required'}});
      if (req.headers['x-chat-primary-device'] !== nodeId) {
        return answer(409, {error: {code: 'chat_primary_changed', message: 'Primary device has changed'}});
      }
      const assistant = url.searchParams.get('assistant');
      if (path === '/api/chat/conversations' && method === 'GET') {
        const items = [...conversations.values()]
          .filter(c => c.assistant === assistant)
          .map(({messages: _m, ...summary}) => summary);
        return answer(200, {items, next_cursor: null});
      }
      if (path === '/api/chat/conversations' && method === 'POST') {
        const id = `c_${(++seq).toString(16).padStart(16, '0')}`;
        const now = stamp();
        const conv = {id, assistant, title: data.title || '新对话', version: 1, created_at: now, updated_at: now, messages: []};
        conversations.set(id, conv);
        const {messages: _m, ...summary} = conv;
        return answer(201, summary);
      }
      const matchMsg = /^\/api\/chat\/conversations\/([^/]+)\/messages$/.exec(path);
      if (matchMsg && method === 'POST') {
        const conv = conversations.get(matchMsg[1]);
        if (!conv || conv.assistant !== assistant) return answer(404, {error: {code: 'not_found', message: 'not_found'}});
        if (data.expected_version !== conv.version) return answer(409, {error: {code: 'version_conflict', message: 'version_conflict'}});
        for (const msg of data.messages) {
          if (Buffer.byteLength(msg.content, 'utf8') > historyMaxBytes) {
            return answer(400, {error: {code: 'invalid_chat_request', message: `message exceeds ${historyMaxBytes} bytes`}});
          }
        }
        const now = stamp();
        for (const msg of data.messages) {
          conv.messages.push({id: `m_${++seq}`, role: msg.role, content: msg.content, created_at: now});
        }
        conv.version += 1;
        conv.updated_at = now;
        const {messages: _m, ...summary} = conv;
        return answer(200, summary);
      }
      const matchConv = /^\/api\/chat\/conversations\/([^/]+)$/.exec(path);
      if (matchConv && method === 'GET') {
        const conv = conversations.get(matchConv[1]);
        if (!conv || conv.assistant !== assistant) return answer(404, {error: {code: 'not_found', message: 'not_found'}});
        return answer(200, {...conv, next_cursor: null});
      }
    }
    if (path === '/api/recent' && method === 'GET' && recentRun) return answer(200, {items: [recentRun]});
    if (path === '/api/runs' && method === 'GET') return answer(200, {items: []});
    if (path === '/api/app-sessions') return answer(200, {sessions: []});
    if (path === '/api/instances' && method === 'GET') return answer(200, {items: []});
    if (path === '/api/instances' && method === 'POST') {
      return answer(201, {id: `ins_${++seq}`, version: '1', ...data, created_at: stamp(), updated_at: stamp()});
    }
    if (path === '/api/runs' && method === 'POST') {
      assert.equal(data.mode, 'copy');
      assert.equal(data.budget_points, 0);
      assert.deepEqual(data.permissions, []);
      assert.ok(req.headers['idempotency-key']);
      return answer(201, {
        id: `run_${++seq}`, instance_id: data.instance_id, app_id: 'copywriter', version: '1', status: 'SUCCEEDED',
        mode: 'copy', budget_points: 0, spent_points: 0, unit: 'points', permissions: [],
        created_at: stamp(), updated_at: stamp(), result: {source: 'template', text: '免费 CPU 文案结果：单手开盖户外水杯。'},
      });
    }
    if (path === '/api/wallet') {
      return answer(200, {
        balance_points: Math.floor(balanceMinor / 100),
        available_points: Math.floor(balanceMinor / 100),
        held_points: 0,
        precision: {unit: 'point_minor', scale: 100, balance_minor: balanceMinor, available_minor: balanceMinor, held_minor: 0},
        unit: 'points',
        items: [],
        items_minor: [{run_id: 'mi_fixture', type: 'charge', amount_minor: 35, unit: 'point_minor', at: stamp()}],
        can_issue_codes: false,
      });
    }
    if (path === '/api/nodes/capabilities') {
      return answer(200, {downloads: [], pairing_available: true, tasks_available: true, task_kinds: ['cpu-summary-v1', 'cpu-render-v1']});
    }
    if (path === '/api/nodes') {
      return answer(200, {items: [{id: nodeId, name: '我的 Windows 电脑', platform: 'windows', arch: 'amd64', version: '2.0.3', status: 'online', last_seen_at: stamp(), expires_at: expires(), busy: false, capabilities: ['cpu-summary-v1', 'chat-history-v1']}]});
    }
    if (path === `/api/nodes/${nodeId}/tasks`) return answer(200, {items: tasks});
    if (path === '/api/model-services') {
      return answer(200, {
        available: true, transport_available: true, inference_available: true, platform_manage_available: false,
        items: [{
          id: sidPersonal, name: '我的 OpenAI', provider_kind: 'openai', base_url: 'https://api.openai.com/v1',
          scope: 'personal', credential_configured: true, enabled: true, revision: 1,
          models: [{id: midPersonal, name: 'GPT-4o', model: 'gpt-4o', enabled: true}],
        }, {
          id: 'ms_' + '7'.repeat(48), name: '兼容服务', provider_kind: 'hops', base_url: 'https://hopsapi.com/v1',
          scope: 'personal', credential_configured: true, enabled: true, revision: 1,
          models: [
            {id: 'mm_' + '7'.repeat(48), name: 'DeepSeek Chat', model: 'deepseek-chat', enabled: true},
            {id: 'mm_' + '8'.repeat(48), name: '停用模型', model: 'disabled', enabled: false},
          ],
        }],
      });
    }
    if (path === '/api/platform/model-catalog') {
      // Strict Core contract: NO fabricated `model` field!
      return answer(200, {
        available: true,
        items: [
          {
            scope: 'platform', service_id: sidPlatform, model_id: midPlatform, revision: 3, provider_kind: 'openai',
            name: '平台 GPT',
            pricing: platformPricing,
            quota: platformQuota,
          },
          {
            scope: 'platform', service_id: sidPlatformGemini, model_id: midPlatformGemini, revision: 2, provider_kind: 'gemini',
            name: '平台 Gemini 2.5 Flash-Lite',
            pricing: {price_version: 1, unit: 'point_minor', input_minor_per_1k: 50, output_minor_per_1k: 150},
            quota: {daily_request_limit: 20, daily_budget_minor: 5000},
          },
          {
            scope: 'platform', service_id: sidPlatformHops, model_id: midPlatformHops, revision: 1, provider_kind: 'hops',
            name: '平台旗舰',
            pricing: {price_version: 1, unit: 'point_minor', input_minor_per_1k: 80, output_minor_per_1k: 240},
            quota: {daily_request_limit: 20, daily_budget_minor: 5000},
          },
        ],
      });
    }
    if (path === '/api/model-inference/authorizations' && method === 'POST') {
      const id = `ma_${(++seq).toString(16).padStart(48, '0')}`;
      authorizations.set(id, data);
      return answer(201, {id, expires_at: new Date(Date.now() + 1800000).toISOString()});
    }
    if (path === '/api/model-inference' && method === 'POST') {
      const lastContent = data.messages.at(-1)?.content ?? '';
      if (lastContent.includes('/fixture-connection-failed')) {
        return answer(502, {error: {code: 'model_connection_failed', message: 'The provider rejected the request before execution'}});
      }
      if (lastContent.includes('/fixture-idempotency-conflict')) {
        return answer(409, {error: {code: 'idempotency_conflict', message: 'Idempotency key already used with different content'}});
      }
      if (lastContent.includes('/fixture-outcome-unknown')) {
        return answer(502, {error: {code: 'model_inference_outcome_unknown', message: 'outcome unknown'}});
      }
      if (data.model_service.scope === 'platform') {
        const auth = data.authorization;
        assert.ok(auth && authorizations.has(auth.id), 'platform inference must reference a created authorization');
        const capCheck = billedModelOutputCap(data.messages, platformPricing, auth.max_charge_minor);
        if (!capCheck.ok) {
          return answer(409, {error: {code: 'model_budget_too_low', message: 'The approved budget does not cover this request'}});
        }
        if (balanceMinor < auth.max_charge_minor) {
          return answer(409, {error: {code: 'insufficient_balance', message: 'Available points do not cover the approved budget'}});
        }
        inferCount++;
        const isLong = lastContent.includes('输出 18KiB');
        const text = isLong
          ? longChinese18k
          : `第 ${inferCount} 轮回复：**按实际 Token 结算**，已收到你的问题。`;
        const inputTokens = isLong ? 400 : lastContent.includes('第三轮') ? 2600 : 200;
        const desiredOutput = isLong ? 800 : lastContent.includes('第三轮') ? 200 : 50;
        const outputTokens = Math.max(1, Math.min(desiredOutput, capCheck.maxOutput));
        const chargeMinor = modelTokenCharge(platformPricing, inputTokens, outputTokens);
        assert.ok(chargeMinor <= data.authorization.max_charge_minor, 'settled charge must not exceed authorized cap');
        balanceMinor = Math.max(0, balanceMinor - chargeMinor);
        return answer(200, {
          text,
          usage: {input_tokens: inputTokens, output_tokens: outputTokens, total_tokens: inputTokens + outputTokens, source: 'provider_reported'},
          billing: {scope: 'platform', status: 'settled', unit: 'point_minor', price_version: 1, held_minor: 0, charged_minor: chargeMinor},
        });
      }
      inferCount++;
      const isLong = lastContent.includes('输出 18KiB');
      const text = isLong
        ? longChinese18k
        : `第 ${inferCount} 轮回复：**按实际 Token 结算**，已收到你的问题。`;
      return answer(200, {
        text,
        usage: {input_tokens: 120, output_tokens: 80, total_tokens: 200, source: 'provider_reported'},
        wallet_points_charged: 0,
      });
    }
    if (path.startsWith('/api/model-inference/') && method === 'GET') {
      return answer(200, {
        status: 'unknown',
        billing: {scope: 'platform', status: 'pending_review', unit: 'point_minor', price_version: 1, held_minor: 600, charged_minor: null},
      });
    }
    return answer(404, {error: {code: 'not_found', message: path}});
  });

  return {
    server, calls, conversations, longBytes,
    setRegistrationOpen: v => { registrationOpen = v; },
    setRecentRun: status => { recentRun = {kind: 'run', id: 'run_fixture', app_id: 'copywriter', status, title: '水杯新品上架文案', updated_at: stamp()}; },
    setBalanceMinor: v => { balanceMinor = v; },
    setPrimaryBound: v => { primaryBound = v; },
    setHistoryMaxBytes: v => { historyMaxBytes = v; },
  };
}

async function noOverflow(page, label) {
  const diff = await page.evaluate('document.documentElement.scrollWidth - innerWidth');
  assert.ok(diff <= 1, `${label}: horizontal overflow ${diff}px`);
}

async function assertInViewportAndClickable(page, selector, label) {
  const info = await page.evaluate(`(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return null;
    const r = el.getBoundingClientRect();
    const cx = Math.max(1, Math.min(innerWidth - 1, r.left + r.width / 2));
    const cy = Math.max(1, Math.min(innerHeight - 1, r.top + r.height / 2));
    const hit = document.elementFromPoint(cx, cy);
    const clickable = !!hit && (hit === el || el.contains(hit) || hit.contains(el));
    return {left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height, ih: innerHeight, iw: innerWidth, clickable};
  })()`);
  assert.ok(info && info.width > 0 && info.height > 0, `${label}: ${selector} missing or zero-size`);
  assert.ok(info.left >= -1 && info.right <= info.iw + 1 && info.top >= -1 && info.bottom <= info.ih + 1,
    `${label}: ${selector} out of viewport (${JSON.stringify(info)})`);
  assert.ok(info.clickable, `${label}: ${selector} obscured / not clickable at center`);
}

async function main() {
  mkdirSync(evidence, {recursive: true});
  const mock = createMockCore();
  await new Promise((resolve, reject) => mock.server.listen(apiPort, '127.0.0.1', resolve).once('error', reject));
  const next = spawn(process.execPath, [require.resolve('next/dist/bin/next'), 'start', '-H', '127.0.0.1', '-p', String(webPort)], {
    cwd: here,
    stdio: 'inherit',
    env: {...process.env, NEXT_TELEMETRY_DISABLED: '1', AETHER_WEB_DIST_DIR: dist, CORE_URL: `http://127.0.0.1:${apiPort}`},
  });
  let browser;
  try {
    for (let i = 0; ; i++) {
      const ok = await fetch(origin, {signal: AbortSignal.timeout(1000)}).then(r => r.ok, () => false);
      if (ok) break;
      if (i > 80 || next.exitCode !== null) throw new Error('Next.js isolated server did not start');
      await sleep(150);
    }
    browser = await launch(evidence);
    const context = await browser.context();
    const page = await context.page();
    await page.reduce();

    // 1. Home page across all 4 viewports
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await page.goto(origin);
      await page.text('一台电脑，');
      await page.text('本地演示 · 示例');
      await assertInViewportAndClickable(page, '.av-demo-badge', `home-${w}x${h}`);
      assert.ok(await page.evaluate('document.querySelector(".av-demo").getBoundingClientRect().top < innerHeight'), `home-${w}x${h}: demo starts in viewport`);
      await noOverflow(page, `home-${w}x${h}`);
      await page.shot(join(evidence, `home-${w}x${h}.png`));
    }
    console.log('PASS home: 4 viewports with badge visible and no overflow');

    // 2. Email dialog 390px bounds (no clipping!) + invite flow
    mock.setRegistrationOpen(false);
    await page.size(390, 844);
    await page.goto(origin);
    await page.click('登录');
    await page.text('注册暂未开放');
    assert.equal(await page.evaluate('document.body.innerText.includes("内测期间，新用户注册需要邀请码")'), false);
    await page.key('Escape');
    mock.setRegistrationOpen(true);
    await page.goto(origin);
    await page.click('登录');
    await page.text('内测期间，新用户注册需要邀请码');
    await page.until('document.activeElement?.id === "av-email"', 'email input focused');
    await page.type('existing@example.test');
    await page.evaluate('document.querySelector("dialog[open] button.av-primary").click()');
    await page.text('已有账号请留空邀请码直接登录');
    const dialogBox = await page.evaluate(`(() => {
      const d = document.querySelector('dialog[open]');
      const r = d.getBoundingClientRect();
      return {left: r.left, right: r.right, width: r.width, scrollWidth: d.scrollWidth, clientWidth: d.clientWidth, iw: innerWidth};
    })()`);
    assert.ok(dialogBox.left >= 10 && dialogBox.right <= dialogBox.iw - 10, `390px email dialog clipped: ${JSON.stringify(dialogBox)}`);
    assert.ok(dialogBox.scrollWidth <= dialogBox.clientWidth + 1, `390px email dialog inner overflow: ${JSON.stringify(dialogBox)}`);
    await page.shot(join(evidence, 'email-dialog-390x844.png'));
    await page.until('document.activeElement?.id === "av-code"', 'code input focused');
    await page.type('012345');
    await page.evaluate('document.querySelector("dialog[open] button.av-primary").click()');
    await page.until('location.pathname === "/dashboard"', 'redirected to /dashboard');
    await page.text('30.00 积分');
    console.log('PASS auth: 390px dialog unclipped and precision 30.00');

    // 3. Dashboard across all 4 viewports (full width, no blue grid bleed, controls clickable)
    await page.until('document.querySelectorAll(".av-composer-actions select option").length >= 4', 'dashboard selector loaded models');
    assert.equal(await page.evaluate('document.querySelector(".av-composer-actions select").value'), '', 'dashboard must not auto-select a paid model');
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await page.goto(origin + '/dashboard');
      await page.text('今天想完成什么？');
      await assertInViewportAndClickable(page, '.av-composer textarea', `dashboard-${w}x${h}`);
      await assertInViewportAndClickable(page, '.av-composer-actions select', `dashboard-${w}x${h}`);
      await assertInViewportAndClickable(page, '.av-spaces a[href="/dashboard/market"]', `store-tab-${w}x${h}`);
      assert.equal(await page.evaluate('document.querySelectorAll(".av-sidebar a[href^=\\"/dashboard/chat/\\"]").length'), 0, 'no model brands in the main sidebar');
      const consoleRect = await page.evaluate('document.querySelector(".av-console").getBoundingClientRect().width');
      assert.ok(Math.abs(consoleRect - w) <= 1, `dashboard-${w}x${h}: .av-console width ${consoleRect} != ${w}`);
      await noOverflow(page, `dashboard-${w}x${h}`);
      await page.shot(join(evidence, `dashboard-${w}x${h}.png`));
    }
    console.log('PASS dashboard: 4 viewports full width, no clipping, controls clickable');

    // Switch spaces inside the same console. Back to work must not change the account, draft or model.
    const inferenceCount = () => mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST').length;
    const beforeNavigation = inferenceCount();
    await page.until('document.querySelector(".av-composer-actions select")?.textContent.includes("平台旗舰")', 'model catalog ready');
    const draftModel = await page.evaluate(`(() => {
      const sel = document.querySelector('.av-composer-actions select');
      sel.value = [...sel.options].find(o => o.textContent.includes('平台旗舰')).value;
      sel.dispatchEvent(new Event('change', {bubbles: true}));
      return sel.value;
    })()`);
    await page.focus('.av-composer textarea');
    await page.type('未提交的工作台草稿');
    await page.click('应用商店');
    await page.focus('.av-market-filter input');
    await page.type('CSV');
    await page.until('document.querySelectorAll(".av-market-grid a").length === 1', 'store filter');
    await page.click('工作台');
    await page.until('document.querySelector(".av-composer-actions select")?.value === ' + JSON.stringify(draftModel), 'mobile model selection restored');
    assert.equal(await page.evaluate('document.querySelector(".av-composer textarea").value'), '未提交的工作台草稿');
    assert.equal(await page.evaluate('document.querySelector(".av-composer .av-send").disabled'), true, 'never authorize on restore');
    await page.click('应用商店');
    await page.until('document.querySelector(".av-market-filter input")?.value === "CSV"', 'store query restored');
    await page.click('打开导航');
    await page.click('AI 对话');
    await page.until('document.querySelectorAll(".av-model-entry").length === 5', 'all enabled personal + platform models');
    await page.text('DeepSeek Chat');
    assert.equal(await page.evaluate('document.body.innerText.includes("停用模型")'), false, 'disabled choices stay hidden');
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await noOverflow(page, `model-picker-${w}x${h}`);
      await page.shot(join(evidence, `model-picker-${w}x${h}.png`));
    }
    await page.focus('input[aria-label="搜索模型"]');
    await page.type('旗舰');
    await page.until('document.querySelectorAll(".av-model-entry").length === 1', 'filter models by name');
    await page.click('使用 平台旗舰 开始新对话');
    await page.until('location.pathname === "/dashboard/chat/general" && document.querySelector(".av-chat-model-row select")?.value === ' + JSON.stringify(draftModel), 'compatible model routed and selected');
    await page.focus('#av-chat-prompt');
    await page.type('独立对话草稿');
    await page.click('应用商店');
    await page.until('!!document.querySelector(".av-market-grid a")', 'return to store');
    await page.click('工作台');
    await page.until('document.querySelector("#av-chat-prompt")?.value === "独立对话草稿"', 'return to the same chat draft');
    await page.until('document.querySelector(".av-chat-model-row select")?.value === ' + JSON.stringify(draftModel), 'chat model restored');
    await page.click('全部模型');
    await page.until('document.querySelector(".av-model-entry a")?.textContent === "继续原对话"', 'preserve private draft instead of overwriting it');
    await page.click('继续原对话');
    await page.until('document.querySelector("#av-chat-prompt")?.value === "独立对话草稿"', 'return to original draft');
    assert.equal(inferenceCount(), beforeNavigation, 'space changes and model selection must not trigger inference');
    console.log('PASS workbench: dynamic models, mobile navigation, store filters, separate drafts, no implicit sends');

    // 4. Dashboard direct chat with bound primary device:
    //    Turn 1 (short, 200/50 -> exact 0.35), Turn 2 (>16 KiB <=24 KiB Chinese reply saved to primary!),
    //    first-viewport composer assertions, Turn 3 dynamic budget cap + re-authorization, model refresh preserves chat,
    //    502 model_connection_failed vs 409 idempotency_conflict, and fullscreen handoff!
    await page.size(1440, 900);
    await page.goto(origin + '/dashboard');
    await page.until('document.querySelectorAll(".av-composer-actions select option").length >= 4', 'models loaded');
    await page.evaluate(`(() => {
      const sel = document.querySelector('.av-composer-actions select');
      const opt = [...sel.options].find(o => o.value.startsWith('platform:') && o.textContent.includes('平台 GPT'));
      sel.value = opt.value;
      sel.dispatchEvent(new Event('change', {bubbles: true}));
    })()`);
    await page.text('确认使用平台模型');
    await page.focus('.av-composer textarea');
    await page.type('第一轮直聊并同步主电脑');
    await page.evaluate('document.querySelector(".av-direct-consent-bar input").click()');
    await page.until('document.querySelector(".av-composer .av-send")?.disabled === false', 'first chat ready after device and history check');
    await page.evaluate('document.querySelector(".av-composer .av-send").click()');
    await page.text('第 1 轮回复');
    await page.text('主电脑已保存');
    await page.text('实扣 0.35 积分');
    await page.text('29.65 积分');
    assert.equal(mock.conversations.size, 1, 'dashboard direct chat persisted conversation to bound primary device');

    // Turn 2: >16 KiB <=24 KiB Chinese reply (still covered by Turn 1 auth since Turn 2 input is short!)
    await page.focus('.av-composer textarea');
    await page.type('请输出 18KiB 中文长回复');
    await page.key('Enter');
    await page.text('长回复测试（超过 16 KiB 且不超过 24 KiB 的中文回复）');
    await sleep(300);
    // Verify 18+ KiB reply was actually saved to primary device!
    const savedConv = [...mock.conversations.values()][0];
    assert.equal(savedConv.messages.length, 4, 'turn 1 + turn 2 (18+ KiB) both persisted to primary');
    assert.equal(Buffer.byteLength(savedConv.messages[3].content, 'utf8'), mock.longBytes, 'full >16 KiB Chinese reply saved byte-for-byte');
    // Assert composer, textarea, model selector, and send button ALL stay in first viewport & clickable on 1440x900!
    await assertInViewportAndClickable(page, '.av-composer textarea', 'direct-chat-long-1440x900');
    await assertInViewportAndClickable(page, '.av-composer-actions select', 'direct-chat-long-1440x900');
    await assertInViewportAndClickable(page, '.av-composer .av-send', 'direct-chat-long-1440x900');
    await page.shot(join(evidence, 'dashboard-direct-chat-1440x900.png'));

    // Turn 3: follow-up after 18+ KiB reply -> exceeds Turn 1 budget cap -> UI warns, disables send, and NEVER auto-raises!
    await page.focus('.av-composer textarea');
    await page.type('第三轮基于 18KiB 长回复继续追问');
    await page.text('高于当前上限');
    await page.text('填入建议上限');
    assert.equal(await page.evaluate('document.querySelector(".av-composer .av-send")?.disabled'), true,
      'send button must remain disabled when context exceeds prior authorized budget');
    // Explicitly test Core 409 model_budget_too_low rejection (distinct from insufficient_balance) if user consents to too-low cap:
    await page.evaluate('document.querySelector(".av-direct-consent-bar input").click()');
    await page.until('document.querySelector(".av-composer .av-send")?.disabled === false', 'send enabled for explicit low-cap test');
    await page.evaluate('document.querySelector(".av-composer .av-send").click()');
    await page.text('当前授权的单次预算上限不足以覆盖本轮上下文');
    assert.equal(await page.evaluate('document.body.innerText.includes("可用积分余额不足")'), false,
      'model_budget_too_low must not be merged with insufficient_balance');
    // Now user explicitly clicks "填入建议上限", first verify insufficient_balance when balance is lower than approved cap:
    await page.click('填入建议上限');
    await page.until('!document.body.innerText.includes("高于当前上限")', 'budget cap updated to suggested amount');
    mock.setBalanceMinor(100);
    await page.evaluate('document.querySelector(".av-direct-consent-bar input").click()');
    await page.until('document.querySelector(".av-composer .av-send")?.disabled === false', 'send button enabled after re-consent');
    await page.evaluate('document.querySelector(".av-composer .av-send").click()');
    await page.text('可用积分余额不足以覆盖本次平台模型预留预算');
    // Restore real balance (2685 minor) and verify Turn 3 succeeds with exact Token settlement:
    mock.setBalanceMinor(2685);
    await page.evaluate('document.querySelector(".av-composer .av-send").click()');
    await page.text('第 3 轮回复');
    const inferCalls = mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST');
    assert.equal(inferCalls.length, 5, '2 prior turns + 1 budget_too_low + 1 insufficient_balance + 1 succeeded turn 3');
    const succeededTurn3 = inferCalls.at(-1);
    assert.equal(succeededTurn3.data.messages.length, 5, 'turn 3 carries all 5 messages');
    assert.equal(Buffer.byteLength(succeededTurn3.data.messages[3].content, 'utf8'), mock.longBytes, 'turn 3 carries full >16 KiB Chinese reply');
    // Cross-assistant switch must warn and never silently drop draft or mix assistants:
    await page.focus('.av-composer textarea');
    await page.type('刷新模型前保留的草稿');
    await page.evaluate(`(() => {
      const sel = document.querySelector('.av-composer-actions select');
      const opt = [...sel.options].find(o => o.textContent.includes('平台旗舰'));
      sel.value = opt.value;
      sel.dispatchEvent(new Event('change', {bubbles: true}));
    })()`);
    await page.text('切换后将开始新会话');
    await page.click('保持当前对话');
    assert.equal(await page.evaluate('document.querySelector(".av-composer textarea").value'), '刷新模型前保留的草稿', 'cancelled switch preserves draft');
    // Model refresh must NOT clear conversation or draft!
    await page.evaluate('document.querySelector("button[aria-label=刷新模型列表]").click()');
    await sleep(300);
    assert.equal(await page.evaluate('document.querySelector(".av-composer textarea").value'), '刷新模型前保留的草稿', 'model refresh must preserve draft');
    assert.equal(await page.evaluate('document.querySelectorAll(".av-direct-messages > li").length'), 6, 'model refresh must preserve conversation');

    // 502 model_connection_failed: definite rejection (released), NOT unknown, send NOT locked
    await page.evaluate('(() => { const ta = document.querySelector(".av-composer textarea"); ta.value = ""; ta.dispatchEvent(new Event("input", {bubbles: true})); })()');
    await page.focus('.av-composer textarea');
    await page.type('/fixture-connection-failed');
    await page.key('Enter');
    await page.text('暂冻积分已释放');
    assert.equal(await page.evaluate('document.querySelector(".av-composer .av-send").disabled'), false, '502 model_connection_failed must not lock resend as unknown');

    // 409 idempotency_conflict: MUST keep original key and offer read-only receipt check!
    await page.evaluate('(() => { const ta = document.querySelector(".av-composer textarea"); ta.value = ""; ta.dispatchEvent(new Event("input", {bubbles: true})); })()');
    await page.focus('.av-composer textarea');
    await page.type('/fixture-idempotency-conflict');
    await page.key('Enter');
    await page.text('请求编号与既有提交冲突');
    assert.equal(await page.evaluate('document.querySelector(".av-composer .av-send").disabled'), true, '409 idempotency_conflict must lock resend');
    const postsBeforeConflictCheck = mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST').length;
    await page.click('只读核对回执');
    await page.text('待核实');
    assert.equal(mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST').length, postsBeforeConflictCheck, '409 receipt check must not resend POST');
    await page.click('清除并继续');

    await page.click('应用商店');
    await page.until('!!document.querySelector(".av-market-grid a")', 'store from direct conversation');
    await page.click('工作台');
    await page.until('document.querySelectorAll(".av-direct-messages > li").length === 6', 'workbench thread restored');
    await page.until('document.querySelector(".av-composer-actions select")?.selectedOptions[0]?.textContent.includes("平台 GPT")', 'workbench model restored');
    assert.equal(inferenceCount(), postsBeforeConflictCheck, 'no rerun on resume');
    await page.until('document.querySelector(".av-direct-consent-bar input")?.checked === false', 'recheck consent on resume');

    // Full-screen handoff: preserves conversation & model without re-sending!
    const postsBeforeHandoff = mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST').length;
    await page.click('全屏对话');
    await page.until('location.pathname === "/dashboard/chat/gpt"', 'handoff navigated to /dashboard/chat/gpt');
    await page.text('长回复测试（超过 16 KiB 且不超过 24 KiB 的中文回复）');
    assert.equal(mock.calls.filter(c => c.path === '/api/model-inference' && c.method === 'POST').length, postsBeforeHandoff, 'fullscreen handoff must not resend inference');
    console.log('PASS dashboard direct chat + 18+ KiB Chinese primary sync + dynamic budget + 502/409 + fullscreen handoff');

    // 5. Fresh chat-* and chat-long-* screenshots across all 4 viewports
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await assertInViewportAndClickable(page, '#av-chat-prompt', `chat-${w}x${h}`);
      await assertInViewportAndClickable(page, '.av-chat-model-row select', `chat-${w}x${h}`);
      await assertInViewportAndClickable(page, '.av-chat-send-btn', `chat-${w}x${h}`);
      await noOverflow(page, `chat-${w}x${h}`);
      await page.shot(join(evidence, `chat-${w}x${h}.png`));
      if (w === 1280 || w === 1440) {
        await page.shot(join(evidence, `chat-long-${w}x${h}.png`));
      }
    }

    // 5b. Old-node 16 KiB rejection test: 18 KiB reply rejected by old node -> accurately reports unsaved range AND subsequent short turn still saves!
    mock.setBalanceMinor(5000);
    mock.setHistoryMaxBytes(16384);
    await page.size(1440, 900);
    await page.focus('#av-chat-prompt');
    await page.type('请输出 18KiB 测试旧节点拒绝');
    await page.evaluate('document.querySelector(".av-chat-consent-bar input").click()');
    await page.until('document.querySelector(".av-chat-send-btn")?.disabled === false', 'new consent after store visit');
    await page.focus('#av-chat-prompt');
    await page.key('Enter');
    await page.text('后续较短轮次仍可继续保存');
    await page.focus('#av-chat-prompt');
    await page.type('旧节点拒绝后的后续短轮');
    await page.text('高于当前上限');
    await page.click('填入建议上限');
    await page.until('!document.body.innerText.includes("高于当前上限")', '5b follow-up budget updated');
    await page.evaluate('document.querySelector(".av-chat-consent-bar input").click()');
    await page.until('document.querySelector(".av-chat-send-btn")?.disabled === false', '5b follow-up send enabled');
    await page.evaluate('document.querySelector(".av-chat-send-btn").click()');
    await page.text('主电脑已保存');
    mock.setHistoryMaxBytes(24576);
    console.log('PASS old-node rejection reports unsaved range and subsequent short turn still saves');

    const beforeResume = inferenceCount();
    await page.click('应用商店');
    await page.until('!!document.querySelector(".av-market-grid a")', 'visit store from saved chat');
    await page.click('工作台');
    await page.text('长回复测试（超过 16 KiB 且不超过 24 KiB 的中文回复）');
    await page.until('document.querySelector(".av-chat-model-row select")?.selectedOptions[0]?.textContent.includes("平台 GPT")', 'long chat model restored');
    assert.equal(inferenceCount(), beforeResume, 'store return must never rerun a chat');

    // 5c. Platform Hops model ("平台旗舰") routed to /dashboard/chat/general (NOT guessed into gpt/gemini)
    await page.goto(origin + '/dashboard/chat/general');
    await page.until('document.querySelectorAll(".av-chat-model-row select option").length >= 2', 'general assistant loaded platform Hops');
    assert.equal(await page.evaluate('[...document.querySelectorAll(".av-chat-model-row select option")].some(o => o.textContent.includes("平台旗舰"))'), true, 'platform Hops visible in general');
    await page.goto(origin + '/dashboard/chat/gemini');
    await page.until('document.querySelectorAll(".av-chat-model-row select option").length >= 2', 'gemini loaded');
    assert.equal(await page.evaluate('[...document.querySelectorAll(".av-chat-model-row select option")].some(o => o.textContent.includes("平台 Gemini 2.5 Flash-Lite"))'), true, 'platform gemini-2.5-flash-lite visible in gemini');
    assert.equal(await page.evaluate('[...document.querySelectorAll(".av-chat-model-row select option")].some(o => o.textContent.includes("平台旗舰"))'), false, 'platform Hops not misrouted to gemini');
    console.log('PASS platform Hops routed to general without alias guessing');

    // 6. Market across all 4 viewports with independent primary CTA
    mock.setBalanceMinor(0);
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await page.goto(origin + '/dashboard/market');
      await page.text('免费（0 积分）');
      await page.text('打开应用');
      await assertInViewportAndClickable(page, '.av-market-grid .av-app-card-cta', `market-${w}x${h}`);
      await noOverflow(page, `market-${w}x${h}`);
      await page.shot(join(evidence, `market-${w}x${h}.png`));
    }
    console.log('PASS market: 4 viewports with visible clickable primary CTA');

    // 7. Wallet, Models, Free CPU App, Devices
    mock.setBalanceMinor(2965);
    await page.size(1440, 900);
    await page.goto(origin + '/dashboard/wallet');
    await page.text('29.65 积分');
    await noOverflow(page, 'wallet-1440x900');
    await page.shot(join(evidence, 'wallet-1440x900.png'));
    await page.size(390, 844);
    await noOverflow(page, 'wallet-390x844');
    await page.shot(join(evidence, 'wallet-390x844.png'));

    await page.size(1440, 900);
    await page.goto(origin + '/dashboard/models');
    await page.text('我的 OpenAI');
    await noOverflow(page, 'models-1440x900');
    await page.shot(join(evidence, 'models-1440x900.png'));
    await page.size(390, 844);
    await noOverflow(page, 'models-390x844');
    await page.shot(join(evidence, 'models-390x844.png'));

    mock.setBalanceMinor(0);
    await page.size(1440, 900);
    await page.goto(origin + '/dashboard/apps/copywriter');
    await page.text('免费执行，不扣除平台积分');
    await page.focus('textarea[name=product]');
    await page.type('500mL 户外水杯');
    await page.click('确认生成商品文案');
    await page.click('确认生成');
    await page.text('免费 CPU 文案结果');

    await page.goto(origin + '/dashboard/devices');
    await page.text('本地 CPU 任务 · 文本摘要');
    await page.text('nt_fixture_001');
    await page.text('本机 CPU 文本摘要回执');
    await noOverflow(page, 'devices-1440x900');
    await page.shot(join(evidence, 'devices-1440x900.png'));

    mock.setRecentRun('RUNNING');
    await page.goto(origin + '/dashboard');
    await page.until('document.querySelector(".av-sidebar .av-recent a small")?.textContent === "运行中"', 'active run in sidebar');
    await page.focus('.av-composer textarea');
    await page.type('整理下一批产品的上架计划');
    await page.shot(join(evidence, 'dashboard-running-1440x900.png'));
    const posts = inferenceCount();
    mock.setRecentRun('SUCCEEDED');
    await page.until('document.querySelector(".av-sidebar .av-recent a small")?.textContent === "已完成"', 'recent tasks refresh in place', 15000);
    assert.equal(await page.evaluate('document.querySelector(".av-composer textarea").value'), '整理下一批产品的上架计划');
    assert.equal(inferenceCount(), posts, 'status refresh is read-only');
    console.log('PASS task status: running to completed without leaving the composer');

    mock.setPrimaryBound(false);
    for (const [w, h] of viewports) {
      await page.size(w, h);
      await page.goto(origin + '/dashboard/chat/gpt');
      await page.until('!!document.querySelector(".av-chat-status-strip .av-chip-accent")', 'temporary chat is available');
      await page.evaluate('document.querySelector(".av-primary-toggle").click()');
      await page.click('历史');
      await page.until('!!document.querySelector(".av-primary-expand") && !!document.querySelector(".av-chat-history-drawer")', 'both panels open');
      await page.click('开启临时聊天');
      await page.until('!document.querySelector(".av-primary-expand, .av-chat-history-drawer") && !!document.querySelector(".av-chat-warning .av-primary")', 'temporary mode closes panels');
      await assertInViewportAndClickable(page, '.av-chat-warning .av-primary', `confirm-temporary-${w}x${h}`);
      assert.equal(await page.evaluate('document.querySelector("#av-chat-prompt").disabled'), true);
      await page.click('确认开启临时聊天');
      await page.until('document.querySelector(".av-primary-toggle [role=status]")?.innerText.includes("临时聊天（仅本页保留）")', 'temporary mode confirmed');
      await assertInViewportAndClickable(page, '#av-chat-prompt', `temporary-${w}x${h}`);
    }
    assert.equal(inferenceCount(), posts, 'opening temporary mode must not send');
    console.log('PASS temporary chat confirmation and composer with both panels expanded at all 4 sizes');

    await page.close();
    console.log(`ALL STRICT-CONTRACT V2 FIXTURE VERIFICATION PASSED. Evidence: ${evidence}`);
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
