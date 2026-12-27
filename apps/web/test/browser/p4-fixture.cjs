const {createServer} = require('node:http');
const {createHash} = require('node:crypto');
const assert = require('node:assert/strict');

const primaryA = 'node_' + 'a'.repeat(48);
const primaryB = 'node_' + 'b'.repeat(48);
const at = '2026-12-26T08:01:00.000Z';
const sessionID = 'aps_' + 'c'.repeat(32);
const personalID = 'ms_' + 'a'.repeat(48);
const service = {
  id: personalID, name: '合成个人服务', provider_kind: 'hops', base_url: 'https://hopsapi.com/v1',
  scope: 'personal', credential_configured: true, enabled: true, revision: 1,
  models: ['gpt-fixture', 'gemini-fixture', 'claude-fixture', 'general-fixture'].map((model, index) =>
    ({id: 'mm_' + String(index + 1).repeat(48), model, name: model, enabled: true})),
};
const sampleRun = {id: 'run_p4_fixture', app_id: 'copywriter', status: 'SUCCEEDED', budget_points: 0, spent_points: 0, unit: 'points', mode: 'copy',
  created_at: at, updated_at: at, config: {product: '合成任务的原始输入', script: '', name: ''}};
const recent = [
  {kind: 'device_session', id: sessionID, title: '合成数字人摘要', app_id: 'livetalking',
    status: 'INTERRUPTED', release: 'unconfirmed', created_at: '2026-12-26T08:02:00.000Z', updated_at: at},
  {kind: 'run', id: sampleRun.id, title: '商品文案', app_id: 'copywriter', status: 'SUCCEEDED', created_at: at, updated_at: at},
];
const pkg = Buffer.alloc(1024, 7);
const terms = '合成安装协议。';
const hash = data => createHash('sha256').update(data).digest('hex');

const release = {platform: 'windows', arch: 'amd64', version: '2.0.44', url: '/api/node/downloads/windows',
  size_bytes: pkg.length, sha256: hash(pkg), terms_version: 'fixture-terms', terms_sha256: hash(terms),
  manifest_sha256: hash('fixture-manifest'), profile: 'base', channel: 'internal-test'};

function fixture(port, webOrigin) {
  const downloadGrants = new Set();
  const calls = [];
  const problems = [];
  const binding = new Map([['alice', null], ['bob', null]]);
  const states = new Map([[primaryA, 'available'], [primaryB, 'available']]);
  const conversations = new Map();
  const dedup = new Map();
  const inference = new Map();
  let sequence = 0;
  const flags = {guard: true, inference: 'ok', write: 'ok', recent: true, recentLimit: 20, loseAppend: 0};
  const scope = (actor, node, assistant) => [actor, node, assistant].join('/');
  const collection = (actor, node, assistant) => {
    const key = scope(actor, node, assistant);
    if (!conversations.has(key)) conversations.set(key, new Map());
    return conversations.get(key);
  };
  function summary(value) {
    const {messages, ...result} = value;
    return result;
  }
  const ids = (prefix) => prefix + '_' + (++sequence);
  function create(assistant, title, messages = []) {
    return {id: ids('c'), assistant, title, version: 1, created_at: at, updated_at: at, messages:
      messages.map(turn => ({...turn, id: ids('m'), created_at: at}))};
  }
  const nodes = () => [primaryA, primaryB].map((id, index) => {
    const state = states.get(id);
    return {id, name: index ? '合成电脑乙' : '合成电脑甲', platform: 'windows', arch: 'amd64', version: '2.0-test',
      status: ['available', 'disabled'].includes(state) ? 'online' : state, expires_at: '2099-01-01T00:00:00Z',
      capabilities: state === 'disabled' ? [] : ['chat-history-v1']};
  }).concat({id: 'node_' + 'f'.repeat(48), name: '不合格的 Linux', platform: 'linux', arch: 'amd64', version: '2.0-test',
    status: 'online', expires_at: '2099-01-01T00:00:00Z', capabilities: ['chat-history-v1']});
  const serve = createServer(async (req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1');
    const path = url.pathname;
    const method = req.method;
    const actor = req.headers.cookie?.match(/(?:^|; )p4_fixture=(alice|bob)(?:;|$)/)?.[1];
    const reply = (status, value, headers = {}) => {
      res.writeHead(status, {'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...headers});
      res.end(value === undefined ? undefined : JSON.stringify(value));
    };
    const error = (status, code) => reply(status, {error: {code, message: code}});
    try {
      let raw = '';
      for await (const chunk of req) raw += chunk;
      const body = raw ? JSON.parse(raw) : undefined;
      const assistant = url.searchParams.get('assistant');
      const cursor = url.searchParams.get('cursor');
      const guard = req.headers['x-chat-primary-device'];
      calls.push({method, path, actor, assistant, cursor, guard, body, url: url.pathname + url.search});
      if (path === '/api/capabilities') return reply(200, {auth_mode: 'email-cookie', owned_gpu_available: false, public_registration_available: true});
      if (path === '/api/apps') return reply(200, {items: []});
      if (!actor) return error(401, 'unauthenticated');
      if (method !== 'GET') assert.equal(req.headers.origin, webOrigin);
      if (path === '/api/session' || path === '/api/session/refresh') {
        if (method === 'DELETE') return reply(204, undefined, {'Set-Cookie': 'p4_fixture=; Max-Age=0; Path=/'});
        return reply(200, {tenant_id: 'fixture_' + actor, display_name: '合成测试账号', balance_points: 30, available_points: 30,
          unit: 'points', demo: false, expires_at: new Date(Date.now() + 7 * 86400000).toISOString()});
      }
      if (path === '/api/nodes') return reply(200, {items: nodes()});
      if (path === '/api/nodes/capabilities') return reply(200, {pairing_available: true, tasks_available: false, downloads: [release]});
      if (path === '/api/node/downloads/windows/terms') return reply(200, {release, terms});
      if (path === '/api/node/downloads/windows/consent') {
        assert.deepEqual(body, {accepted: true, version: release.version, sha256: release.sha256,
          terms_version: release.terms_version, terms_sha256: release.terms_sha256, manifest_sha256: release.manifest_sha256});
        downloadGrants.add(actor);
        return reply(204);
      }
      if (path === '/api/node/downloads/windows') {
        if (!downloadGrants.delete(actor)) return error(403, 'consent_required');
        res.writeHead(200, {'Content-Type': 'application/octet-stream', 'Content-Length': pkg.length});
        return res.end(pkg);
      }
      if (path === '/api/recent') {
        if (!flags.recent) return error(404, 'not_found');
        assert.ok(cursor === null || cursor === 'recent_1');
        return reply(200, {items: recent.slice(cursor ? 1 : 0, cursor ? 2 : flags.recentLimit), next_cursor: !cursor && flags.recentLimit === 1 ? 'recent_1' : null});
      }
      if (path === '/api/runs') {
        assert.ok(cursor === null || cursor === 'runs_1');
        return reply(200, {items: cursor ? [] : [sampleRun], next_cursor: cursor ? null : 'runs_1'});
      }
      if (path === '/api/runs/' + sampleRun.id) return reply(200, sampleRun);
      if (path === '/api/model-services') return reply(200, {available: true, transport_available: true, inference_available: true, items: [service]});
      if (path === '/api/model-inference' && method === 'POST') {
        assert.match(body.idempotency_key, /^mi_[a-f0-9]{48}$/);
        assert.equal(body.purpose, 'chat');
        assert.equal(body.consent, true);
        assert.equal(body.model_service.scope, 'personal');
        assert.equal(body.model_service.service_id, personalID);
        assert.equal(body.model_service.revision, 1);
        const model = service.models.find(item => item.id === body.model_service.model_id);
        assert.ok(model, 'only documented fixture models may be selected');
        assert.ok(!inference.has(body.idempotency_key), 'model executes once for a key');
        assert.ok(body.messages.length <= 9 && body.messages.length % 2 === 1);
        assert.ok(body.messages.every((message, i) => message.role === (i % 2 ? 'assistant' : 'user') && Buffer.byteLength(message.content) <= 4000));
        assert.ok(body.messages.reduce((bytes, message) => bytes + Buffer.byteLength(message.content), 0) <= 12000);
        if (flags.inference === 'revision') {flags.inference = 'ok'; return error(409, 'model_revision_conflict');}
        const usage = {input_tokens: 12, output_tokens: 3, total_tokens: 15, source: 'provider_reported'};
        const outcome = flags.inference;
        flags.inference = 'ok';
        inference.set(body.idempotency_key, {actor, status: outcome === 'unknown' ? 'unknown' : 'confirmed', ...(outcome === 'unknown' ? {} : {usage})});
        if (outcome === 'unknown') return error(502, 'model_inference_outcome_unknown');
        return reply(200, {text: '合成模型回复 · ' + model.model + ' · 第 ' + ((body.messages.length + 1) / 2) + ' 轮', usage, wallet_points_charged: 0});
      }
      if (path.startsWith('/api/model-inference/') && method === 'GET') {
        const receipt = inference.get(path.split('/').at(-1));
        if (!receipt || receipt.actor !== actor) return error(404, 'not_found');
        const {actor: owner, ...view} = receipt;
        return reply(200, {...view, wallet_points_charged: 0});
      }
      if (path === '/api/chat/primary-device') {
        if (method === 'DELETE') {
          binding.set(actor, null);
          return reply(204);
        }
        if (method === 'PUT') {
          if (states.get(body.node_id) !== 'available') return error(409, 'chat_device_not_eligible');
          binding.set(actor, body.node_id);
        }
        const node_id = binding.get(actor);
        return reply(200, {node_id, status: node_id ? states.get(node_id) : 'unbound'},
          flags.guard ? {'X-Chat-Primary-Device': 'required'} : {});
      }
      const match = /^\/api\/chat\/conversations(?:\/([\w-]+)(\/messages)?)?$/.exec(path);
      if (!match) return error(404, 'not_found');
      assert.ok(['gpt', 'gemini', 'claude', 'general'].includes(assistant));
      if (method !== 'GET' && flags.write === 'switch') {
        flags.write = 'ok';
        binding.set(actor, primaryB);
      }
      const [, id, append] = match;
      if (method === 'GET' && await flags.beforeRead?.({id, assistant, guard, actor})) return error(503, 'chat_device_unavailable');
      const node = binding.get(actor);
      if (!node) return error(409, 'chat_primary_required');
      if (guard !== node) return error(409, 'chat_primary_changed');
      if (states.get(node) !== 'available') return error(503, 'chat_device_unavailable');
      const rows = collection(actor, node, assistant);
      const current = rows.get(id);
      const slice = (items, size) => {
        const offset = cursor === null ? 0 : Number(cursor.replace('page_', ''));
        const end = offset + size;
        return {items: items.slice(offset, end), next_cursor: end < items.length ? 'page_' + end : null};
      };
      if (method === 'GET') {
        if (!id) {
          const limit = Number(url.searchParams.get('limit'));
          assert.ok(limit === 5 || limit === 20);
          return reply(200, slice([...rows.values()].reverse().map(summary), 5));
        }
        if (!current) return error(404, 'not_found');
        const {items, next_cursor} = slice(current.messages, 4);
        return reply(200, {...summary(current), messages: items, next_cursor});
      }
      assert.match(body.operation_id, /^[a-zA-Z0-9_-]{1,128}$/);
      const key = scope(actor, node, assistant) + '/' + body.operation_id;
      const payload = JSON.stringify([method, id, append, body]);
      const prior = dedup.get(key);
      if (prior) return prior.payload === payload ? reply(prior.status, prior.result) : error(409, 'operation_conflict');
      if (id && !current) return error(404, 'not_found');
      const fault = append && flags.loseAppend && --flags.loseAppend === 0 ? 'unknown' : flags.write;
      flags.write = 'ok';
      if (fault === 'conflict') {
        assert.ok(current);
        current.version++;
      }
      if (id && body.expected_version !== current.version) return error(409, 'version_conflict');

      let result;
      const status = !id ? 201 : method === 'DELETE' ? 204 : 200;
      if (!id) {
        const row = create(assistant, body.title || '新对话');
        rows.set(row.id, row);
        result = summary(row);
      } else if (method === 'DELETE') rows.delete(id);
      else {
        current.version++;
        if (append) {
          assert.ok(body.messages.length <= 2 && body.messages.length > 0);
          current.messages.push(...body.messages.map(turn => ({...turn, id: ids('m'), created_at: at})));
        } else current.title = body.title;
        result = summary(current);
      }
      dedup.set(key, {payload, status, result});
      if (fault === 'unknown') {states.set(node, 'offline'); return error(504, 'chat_device_timeout');}
      return reply(status, result);
    } catch (problem) {
      problems.push(problem);
      return error(500, 'fixture_failure');
    }
  });
  return {flags, calls, problems, binding, states, collection, sessionID, seed(actor, node, assistant, title, messages) {
    const row = create(assistant, title, messages);
    collection(actor, node, assistant).set(row.id, row);
    return row;
  }, start: () => new Promise((resolve, reject) => {serve.once('error', reject); serve.listen(port, '127.0.0.1', resolve);}),
  close: () => new Promise(resolve => {serve.close(resolve); serve.closeAllConnections();})};
}

module.exports = {fixture, primaryA, primaryB, sampleRun};
