const {createServer} = require('node:http');
const {createHash} = require('node:crypto');
const assert = require('node:assert/strict');

const DAY = 86400000;
const cookieName = '__Host-aetherhub_session';
const accountA = 'fixture-a@example.test';
const accountB = 'fixture-b@example.test';
const ownerEmail = 'operator@example.test';
const accountC = 'fixture-c@example.test';
const inviteA = `inv_${'a'.repeat(48)}`;
const inviteB = `inv_${'b'.repeat(48)}`;
const invitationExpired = `inv_${'e'.repeat(48)}`;
const windowsPath = '/api/node/downloads/windows';
const terms = '合成内测协议，仅用于本地浏览器夹具。';
const installer = Buffer.alloc(8192, 0x51);
const digest = value => createHash('sha256').update(value).digest('hex');
const release = profile => ({platform: 'windows', arch: 'amd64', version: '2.0.3', url: windowsPath,
  size_bytes: installer.length, sha256: digest(installer), terms_version: 'internal-qa', terms_sha256: digest(terms),
  manifest_sha256: digest(`manifest-${profile}`), profile, channel: 'internal-test',
  ...(profile === 'cuda-unsigned-test' ? {unsigned: true, distribution_policy: 'active-registered-opt-in-v1'} : {})});
const copywriter = {
  id: 'copywriter', name: '商品文案', description: '为商品整理卖点和上架文案。', kind: 'copy', category: 'content',
  version: '1', permissions: [], minimum_budget_points: 0, platform_fee_points: 0, copy_fee_points: 0, price_cents_per_minute: 0,
};
const live = {
  id: 'livetalking', name: 'AI 数字人', description: '使用自己的设备进行数字人播报。', kind: 'live',
  version: '1', permissions: ['media'], execution: 'user_node', capability: 'livetalking-cuda-v1', price_cents_per_minute: 0,
};
const csv = {...copywriter, id: 'csv-insights', name: 'CSV 数据洞察', kind: 'offline', category: 'analytics'};
const knowledge = {...copywriter, id: 'knowledge-digest', name: '知识检索摘要', kind: 'offline', category: 'knowledge'};
const catalog = [copywriter, live, ...Array.from({length: 28}, (_, i) => ({
  ...copywriter, id: `fixture-${i}`, name: `示例目录卡片 ${i}`,
})), csv, knowledge];

function fixture() {
  const calls = [];
  const sessions = new Map();
  const challenges = new Map();
  const delegated = new Set();
  const accounts = new Map([[ownerEmail, {tenant: 'fixture_owner', name: '夹具管理员', balance: 30, ledger: [], owner: true,
    runs: new Map(), instances: []}]]);
  const invites = new Map([[inviteA, Infinity], [inviteB, Infinity], [invitationExpired, 0]]);
  const consents = new Map();
  const flags = {
    registration: true, delivery: 'accepted', startStatus: 202, catalog: 'full',
    recommendation: 'exact', submission: 'success', terminalCursor: null, lookupMisses: 0,
    package: 'none', downloadError: false, wrongHash: false, wrongTerms: false, device: false, inviteRateLimit: false,
  };
  const problems = [];
  let sequence = 0;
  let pairedActor;
  const id = prefix => `${prefix}_${(++sequence).toString(16).padStart(48, '0')}`;
  const stamp = () => new Date().toISOString();
  const precision = account => ({unit: 'point_minor', scale: 100, balance_minor: account.balance * 100,
    available_minor: account.balance * 100, held_minor: 0});
  const session = (account, expiry) => ({
    tenant_id: account.tenant, display_name: account.name, balance_points: account.balance,
    available_points: account.balance, precision: precision(account), unit: 'points', demo: false, expires_at: expiry,
  });
  const expires = days => new Date(Date.now() + days * DAY).toISOString();
  const withCookie = token => ({
    'Set-Cookie': `${cookieName}=${token}; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=${token ? 604800 : 0}`,
  });
  const server = createServer(async (req, res) => {
    try {
      const url = new URL(req.url, 'http://127.0.0.1');
      const path = url.pathname;
      const method = req.method;
      const token = req.headers.cookie?.match(new RegExp(`(?:^|; )${cookieName}=([^;]+)`))?.[1];
      const active = sessions.get(token);
      const account = active?.account;
      const key = req.headers['idempotency-key'];
      let input = '';
      for await (const chunk of req) input += chunk;
      const data = input ? JSON.parse(input) : undefined;
      calls.push({method, path, query: url.search, key, actor: account?.tenant, authorized: !!req.headers.authorization,
        ...(path === '/api/auth/email/verify' || path === '/api/auth/email/start' ? {includesInvite: !!data?.invite_code} : {})});
      function answer(status, value, headers = {}) {
        res.writeHead(status, {'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...headers});
        res.end(value === undefined ? undefined : JSON.stringify(value));
      }
      const deny = (status, code, headers) => answer(status, {error: {code, message: code}}, headers);

      if (path === '/api/capabilities') return answer(200, {
        auth_mode: 'email-cookie', demo_accounts_enabled: false, registration_available: false, public_registration_available: flags.registration, invite_required: true, owned_gpu_available: true,
      });
      if (path === '/api/apps') {
        if (flags.catalog === 'error') return deny(503, 'unavailable');
        return answer(200, {items: flags.catalog === 'empty' ? [] : catalog});
      }
      const appId = path.match(/^\/api\/apps\/([\w-]+)$/)?.[1];
      if (appId) {
        const app = catalog.find(item => item.id === appId);
        return app ? answer(200, app) : deny(404, 'not_found');
      }
      if (path === '/api/node/downloads') return answer(200, {downloads: []});
      if (path === '/api/auth/email/start') {
        assert.equal(method, 'POST');
        assert.ok([accountA, accountB, accountC, ownerEmail].includes(data.email));
        assert.deepEqual(Object.keys(data), data.invite_code ? ['email', 'invite_code'] : ['email']);
        if (data.invite_code && !(invites.get(data.invite_code) > Date.now())) return deny(400, 'invalid_invite');
        if (flags.startStatus === 429) return deny(429, 'email_rate_limited', {'Retry-After': '1'});
        if (flags.startStatus === 503) return deny(503, 'email_unavailable');
        const challenge = id('ech');
        challenges.set(challenge, {email: data.email, used: false});
        return answer(202, {challenge_id: challenge, expires_in: 600, resend_after: 60, delivery: flags.delivery});
      }
      if (path === '/api/auth/email/verify') {
        assert.equal(method, 'POST');
        const challenge = challenges.get(data.challenge_id);
        if (!challenge || challenge.email !== data.email || data.code !== '012345') return deny(400, 'invalid_code');
        if (challenge.used) return deny(409, 'challenge_used');
        const newAccount = !accounts.has(challenge.email);
        if (newAccount && !flags.registration) return deny(403, 'account_unavailable');
        if (newAccount) {
          if (!data.invite_code) return deny(400, 'invite_required');
          if (flags.inviteRateLimit) return deny(429, 'email_rate_limited', {'Retry-After': '1'});
          if (!(invites.get(data.invite_code) > Date.now())) return deny(400, 'invalid_invite');
          invites.delete(data.invite_code);
          accounts.set(challenge.email, {
            tenant: id('tenant'), name: challenge.email === accountA ? '夹具账号 A' : challenge.email === accountB ? '夹具账号 B' : '夹具账号 C', balance: 30,
            eligible: true,
            instances: [], runs: new Map(), ledger: [{run_id: id('grant'), type: 'credit', amount_points: 30, at: stamp(), unit: 'points'}],
          });
        }
        challenge.used = true;
        const owner = accounts.get(challenge.email);
        const credential = id('cookie');
        const expiry = expires(5);
        sessions.delete(token);
        sessions.set(credential, {account: owner, expiry});
        return answer(200, {...session(owner, expiry), new_account: newAccount}, withCookie(credential));
      }
      if (path === '/api/session' && method === 'DELETE') {
        sessions.delete(token);
        return answer(204, undefined, withCookie(''));
      }
      if (!account) return deny(401, 'unauthorized');
      if (path === '/api/session' && method === 'GET') return answer(200, session(account, active.expiry));
      if (path === '/api/session/refresh') {
        assert.equal(method, 'POST');
        assert.equal(input, '');
        active.expiry = expires(7);
        return answer(200, session(account, active.expiry), withCookie(token));
      }
      if (path === '/api/instances') {
        if (method === 'GET') return answer(200, {items: account.instances});
        assert.equal(method, 'POST');
        assert.ok(data.config.product.trim() && [...data.config.product].length <= 120 && Buffer.byteLength(data.config.product) <= 480);
        if ([csv.id, knowledge.id].includes(data.app_id)) assert.ok(data.config.script.trim() && [...data.config.script].length <= 12000);
        const instance = {id: id('ins'), version: '1', ...data, created_at: stamp(), updated_at: stamp()};
        account.instances.unshift(instance);
        return answer(201, instance);
      }
      if (path === '/api/assist/recommend') {
        assert.equal(method, 'POST');
        assert.ok(data.query.trim());
        const mode = flags.recommendation;
        if (mode === 'error') return deny(503, 'unavailable');
        if (mode === 'offline') {
          const app = data.query.includes('CSV') ? csv : knowledge;
          return answer(200, {match: 'exact', candidates: [{app_id: app.id, reason: '合成离线推荐',
            prefill: {product: app === csv ? app.name : '', script: ''}}]});
        }
        const candidates = [
          {app_id: live.id, reason: '适合准备播报', prefill: {script: '合成推荐台词'}},
          {app_id: copywriter.id, reason: '适合准备商品文案', prefill: {product: '预填的测试商品'}},
        ];
        return answer(200, {match: mode, candidates: mode === 'exact' ? candidates.slice(0, 1) : mode === 'none' ? [] : candidates});
      }
      if (path === '/api/runs' && method === 'POST') {
        assert.ok(key);
        assert.ok(!account.runs.has(key), 'No test flow should resubmit a key');
        assert.equal(data.mode, 'copy');
        assert.equal(data.budget_points, 0);
        assert.deepEqual(data.permissions, []);
        const instance = account.instances.find(item => item.id === data.instance_id);
        assert.ok(instance && [copywriter.id, csv.id, knowledge.id].includes(instance.app_id));
        const succeeded = flags.submission !== 'failed';
        const result = instance.app_id === csv.id ? {source: 'offline', text: `CSV 检查报告 · 数据行：${instance.config.script.trimEnd().split('\n').length - 1}`} :
          instance.app_id === knowledge.id ? {source: 'offline', text: `[原文第 ${instance.config.script.split('\n').findIndex(line => line.includes('保修')) + 1} 行] 保修需要提供订单编号。`} :
          {source: 'template', text: `合成模板结果 · ${instance.config.product}`};
        const at = stamp();
        const run = {
          id: id('run'), instance_id: instance.id, app_id: instance.app_id, version: '1', status: succeeded ? 'SUCCEEDED' : 'FAILED',
          mode: 'copy', budget_points: 0, spent_points: 0, permissions: [], unit: 'points', created_at: at, updated_at: at,
          config: instance.config, ...(succeeded ? {result} : {}),
        };
        account.runs.set(key, run);
        if (flags.submission === 'lost') return res.destroy();
        const {config, ...receipt} = run;
        return answer(201, receipt);
      }
      if (path === '/api/recent' && method === 'GET') {
        const items = [...account.runs.values()].reverse().map(({id, app_id, status, created_at, updated_at}) =>
          ({kind: 'run', id, app_id, title: catalog.find(app => app.id === app_id).name, status, created_at, updated_at}));
        if (items.length && url.searchParams.get('cursor') === 'fixture-next.page') {
          return answer(200, {items: [{...items[0], id: 'run_fixture_paginated', updated_at: '2020-01-01T00:00:00Z'}],
            next_cursor: flags.terminalCursor});
        }
        return answer(200, {items: items.slice(0, Number(url.searchParams.get('limit') || 20)),
          ...(items.length ? {next_cursor: 'fixture-next.page'} : {})});
      }
      if (path === '/api/runs' && method === 'GET') {
        assert.equal(url.searchParams.get('limit'), '20');
        const summarize = ({id, app_id, status, budget_points, spent_points, updated_at}) => ({id, app_id, status, budget_points, spent_points, updated_at});
        const ordered = [...account.runs.values()].sort((a, b) => b.updated_at.localeCompare(a.updated_at) || a.id.localeCompare(b.id));
        if (url.searchParams.get('cursor') === 'fixture-next.page') {
          return answer(200, {items: [{...summarize(ordered[0]), id: 'run_fixture_paginated', updated_at: '2020-01-01T00:00:00Z'}],
            next_cursor: flags.terminalCursor});
        }
        return answer(200, {items: ordered.map(summarize), ...(ordered.length ? {next_cursor: 'fixture-next.page'} : {})});
      }
      if (path === '/api/runs/by-idempotency-key' && method === 'GET') {
        assert.ok(key);
        assert.equal(url.search, '');
        const run = account.runs.get(key);
        if (run && flags.lookupMisses-- <= 0) return answer(200, run);
        return deny(404, 'not_found');
      }
      if (path.startsWith('/api/runs/') && method === 'GET') {
        const run = [...account.runs.values()].find(item => path.endsWith('/' + item.id));
        return run ? answer(200, run) : deny(404, 'not_found');
      }
      if (path === '/api/wallet') return answer(200, {
        balance_points: account.balance, available_points: account.balance, held_points: 0, unit: 'points', items: account.ledger,
        precision: precision(account),
        items_minor: account.ledger.map(({type, run_id, at, amount_points}) =>
          ({type, run_id, at, amount_minor: amount_points * 100, unit: 'point_minor'})),
        can_issue_codes: !!account.owner || delegated.has(account),
        can_manage_admins: !!account.owner,
      });
      if (path === '/api/owner/email-admins') {
        if (!account.owner) return deny(403, 'owner_required');
        if (method === 'GET') return answer(200, {admins: [...accounts.keys()].filter(address => delegated.has(accounts.get(address)))});
        assert.equal(method, 'POST');
        const target = accounts.get(data.email);
        if (!target || target.owner) return deny(409, 'admin_target_unavailable');
        if (data.action === 'grant') delegated.add(target);
        else if (data.action === 'remove') delegated.delete(target);
        else return deny(400, 'invalid_admin_request');
        return answer(200, {admin: delegated.has(target)});
      }
      if (path === '/api/owner/invites') {
        if (!account.owner && !delegated.has(account)) return deny(403, 'wallet_owner_required');
        if (!flags.registration) return deny(503, 'registration_unavailable');
        assert.deepEqual(data, {});
        const code = id('inv');
        invites.set(code, Date.now() + DAY);
        return answer(201, {code, expires_at: expires(1)});
      }
      const windows = account.eligible && flags.package !== 'none' ? release(flags.package) : undefined;
      if (path === '/api/nodes/capabilities') {
        if (flags.downloadError) return deny(503, 'unavailable');
        return answer(200, {downloads: windows ? [windows] : [], internal_test_only: true, pairing_available: true, gpu_platforms: ['windows'], tasks_available: false});
      }
      if (path === `${windowsPath}/terms`) {
        assert.equal(url.search, '');
        return windows ? answer(200, {release: windows, terms: flags.wrongTerms ? '合成篡改样本' : terms}) : deny(404, 'not_found');
      }
      if (path === `${windowsPath}/consent`) {
        assert.equal(method, 'POST');
        if (!windows) return deny(404, 'not_found');
        const {version, sha256, terms_version, terms_sha256, manifest_sha256, unsigned} = windows;
        assert.deepEqual(data, {accepted: true, version, sha256, terms_version, terms_sha256, manifest_sha256,
          ...(unsigned ? {unsigned_risk_accepted: true} : {})});
        consents.set(account.tenant, manifest_sha256);
        return answer(204);
      }
      if (path === windowsPath) {
        if (!windows) return deny(404, 'not_found');
        if (consents.get(account.tenant) !== windows.manifest_sha256) return deny(403, 'windows_terms_required');
        assert.equal(req.headers.range, undefined);
        assert.equal(url.search, '');
        const content = flags.wrongHash ? Buffer.alloc(installer.length, 0x59) : installer;
        res.writeHead(200, {'Content-Type': 'application/octet-stream', 'Content-Length': content.length, 'Cache-Control': 'private, no-store, no-transform'});
        res.write(content.subarray(0, 2048));
        setTimeout(() => res.end(content.subarray(2048)), 900);
        return;
      }
      if (path === '/api/nodes') return answer(200, {items: flags.device && pairedActor === account.tenant ? [{id: 'node_fixture', name: '合成主机', platform: 'windows', arch: 'amd64',
        version: '2.0.3', status: 'online', last_seen_at: stamp(), expires_at: expires(7), busy: false,
        capabilities: ['chat-history-v1']}] : []});
      if (path === '/api/nodes/node_fixture/tasks') return answer(200, {items: []});
      if (path === '/api/nodes/pair/inspect') {
        assert.deepEqual(data, {user_code: 'ABCDE-FGHJK'});
        return answer(200, {name: '合成配对电脑', platform: 'windows', arch: 'amd64', version: '2.0.3', expires_at: expires(1)});
      }
      if (path === '/api/nodes/pair/approve') {
        assert.deepEqual(data, {user_code: 'ABCDE-FGHJK'});
        pairedActor = account.tenant;
        flags.device = true;
        return answer(200, {status: 'approved'});
      }
      if (path === '/api/app-sessions') return answer(200, {sessions: []});
      if (path === '/api/chat/primary-device' && method === 'GET') {
        return answer(200, {node_id: null, status: 'unbound'}, {'X-Chat-Primary-Device': 'required'});
      }
      if (path === '/api/platform/model-catalog' && method === 'GET') return answer(200, {items: [], available: false});
      if (path === '/api/model-services') return answer(200, {items: [], available: true, transport_available: false});
      problems.push(`Unexpected mock route: ${method} ${path}`);
      return deny(404, 'not_found');
    } catch (error) {
      problems.push(error.code || error.name);
      res.writeHead(500).end();
    }
  });
  return {server, calls, flags, problems};
}
module.exports = {fixture, accountA, accountB, accountC, ownerEmail, inviteA, inviteB, invitationExpired, cookieName, windowsPath};
