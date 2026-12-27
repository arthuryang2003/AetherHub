import test from 'node:test';
import assert from 'node:assert/strict';
import { rejectLegacyChat } from './api.mjs';
import { approvedMarker, inspectSockets, mailbox, managedProfile, primaryHeader, syntheticAddress, validateInstance } from './common.mjs';
import { claimOperation, rejectedGuard, switchBinding } from './p34.mjs';
import { assistants, commandFields, coreReplay, deviceReplay, heartbeatFields, memoryNode, noAccountFields, recentPage, summaryFields }
  from './p34-assertions.mjs';

const marker = 'a'.repeat(32);
const now = Date.parse('2026-12-26T08:00:00Z');
const stamp = new Date(now).toISOString();
const account = 'cha_' + 'b'.repeat(64);
const foreign = 'cha_' + 'c'.repeat(64);
const device = 'node_' + 'd'.repeat(48);
const id = 'chreq_' + 'e'.repeat(48);
const title = 'fixture-private-title';
const message = 'fixture-private-message';

test('managed Web proof is pinned to profile, approved instance, policy and live listener shape', () => {
  const webProfile = '.next-p3-real-aB123x';
  const profile = managedProfile(webProfile);
  const options = { webProfile, marker, needWeb: true, now };
  const proof = {
    instance: marker, origin: profile.gatewayOrigin, mailpit: profile.mailpitOrigin, ca_file: profile.publicCA,
    expires_at: new Date(now + 25000).toISOString(),
    database: { name: 'aetherhub_v2', host: '127.0.0.1', port: 57032, auth: 'scram-sha-256' },
    pids: { launcher: 100, postgres: 101, smtp: 102, mailpit: 102, caddy: 103, core: 104, agents: 105, web: 106 },
    isolation: { tcp_loopback_listeners_verified: true, public_registration_available: true,
      invite_required: true, windows_artifacts_configured: false },
    egress: { http_proxy: 'http://127.0.0.1:1', https_proxy: 'http://127.0.0.1:1', no_proxy: '127.0.0.1,127.0.0.2',
      proxy_port_unused: true, smtp: '127.0.0.1:57025', smtp_recipient_domain: 'example.test', smtp_relay_configured: false,
      ses_configured: false, model_service_transport_enabled: false, model_service_inference_enabled: false,
      provider_credentials_passed: false },
  };
  assert.equal(validateInstance(proof, options), proof);
  assert.throws(() => validateInstance(proof, { ...options, marker: undefined }), /approved instance/);
  assert.throws(() => validateInstance(proof, { ...options, marker: 'b'.repeat(32) }), /does not match/);
  assert.throws(() => validateInstance(proof, { ...options, now: now + 25000 }), /unfresh/);
  assert.throws(() => validateInstance({ ...proof, origin: 'https://127.0.0.2:56443' }, options), /unapproved gateway/);
  assert.throws(() => validateInstance({ ...proof, mailpit: 'http://127.0.0.1:56825' }, options), /unapproved gateway/);
  assert.throws(() => validateInstance({ ...proof, ca_file: managedProfile().publicCA }, options), /CA file/);
  assert.throws(() => validateInstance({ ...proof, pids: { ...proof.pids, web: undefined } }, options), /service PID/);
  assert.throws(() => validateInstance({ ...proof, egress: { ...proof.egress, smtp_relay_configured: true } }, options), /egress/);
  for (const value of ['https://127.0.0.2:57043', '../.next-p3-real-aB123x', '.next-p3-real-aB123x/profile', 'local-dev']) {
    assert.throws(() => managedProfile(value), /managed Web runtime/);
  }
  assert.throws(() => approvedMarker('https://127.0.0.2:57043'), /approved instance/);
  const table = Object.entries(profile.listeners).map(([service, address]) =>
    ` TCP ${address} 0.0.0.0:0 LISTENING ${proof.pids[service]}`).join('\n');
  assert.equal(inspectSockets(table, proof, webProfile).watched, 7);
  assert.throws(() => inspectSockets(table.replace('57081 0.0.0.0:0 LISTENING 106', '57081 0.0.0.0:0 LISTENING 116'),
    proof, webProfile), /mismatch for web/);
  assert.throws(() => inspectSockets(table + '\n TCP 0.0.0.0:57043 0.0.0.0:0 LISTENING 103', proof, webProfile), /mismatch for caddy/);
});

test('Mailpit only delivers a selected run-scoped synthetic recipient to the test', async () => {
  const env = { marker, run: 'd'.repeat(32) };
  const address = syntheticAddress(env, 'joint-owner');
  const selected = { ID: 'm_1', To: [{ Address: address }] };
  let messages = [selected, { ID: 'm_2', To: [{ Address: syntheticAddress(env, 'joint-peer') }] }];
  env.mail = async () => ({ status: 200, json: { messages } });
  assert.equal((await mailbox(env, 'joint-owner')).length, 1);
  messages = [{ ...selected, To: [...selected.To, { Address: 'out-of-scope@outside.invalid' }] }];
  await assert.rejects(mailbox(env, 'joint-owner'), /out of test account scope/);
  await assert.rejects(mailbox(env, 'out-of-scope@outside.invalid'), /unmarked test identity/);
});

test('exact legacy payloads, legacy proxy 404 and valid no-primary 409 are all required', async () => {
  const make = (badStep, replacement) => {
    const base = '/api/chat/conversations';
    const modern = base + '?assistant=gpt';
    const proxy = '/api/chat/agents/gpt/conversations';
    const run = '0'.repeat(32);
    const apiError = (status, code) => ({ status, json: { error: { code } } });
    const invalid = apiError(400, 'invalid_chat_request');
    const unbound = apiError(409, 'chat_primary_required');
    const runs = { status: 200, json: { items: [], next_cursor: null } };
    const wallet = { status: 200, json: { balance_points: 30 } };
    const rows = [
      ['GET', '/api/wallet', wallet], ['GET', '/api/runs?limit=20', runs],
      ['POST', base, invalid], ['POST', modern, invalid],
      ['POST', base + '/chat_' + run + '/messages?assistant=gpt', invalid],
      ['POST', proxy, apiError(404, 'not_found')],
      ['POST', proxy + '/ac_' + run + '/messages', apiError(404, 'not_found')],
      ['GET', '/api/chat/primary-device', { status: 200, headers: { [primaryHeader.toLowerCase()]: 'required' },
        json: { status: 'unbound', node_id: null } }],
      ['GET', modern, unbound], ['POST', modern, unbound],
      ['GET', '/api/runs?limit=20', runs], ['GET', '/api/wallet', wallet],
    ];
    let next = 0;
    const call = async (method, path, body, headers) => {
      const index = next++;
      const [verb, url, response] = rows[index];
      assert.equal(method === verb && path === url, true, 'unexpected request');
      if (index === 2 || index === 3) {
        assert.equal(Object.keys(body).join() === 'title' && body.title.endsWith('-legacy-title'), true);
        assert.equal(Boolean(headers?.['Idempotency-Key']), index === 3);
      }
      if (index === 9) assert.equal(typeof body.operation_id, 'string');
      return index === badStep ? replacement : response;
    };
    return { run: () => rejectLegacyChat({ run }, { call }), complete: () => next === rows.length };
  };
  const baseline = make();
  await baseline.run();
  assert.equal(baseline.complete(), true);
  await assert.rejects(make(2, { status: 404 }).run(), /without assistant HTTP 404 expected 400/);
  await assert.rejects(make(2, { status: 400, json: { error: { code: 'invalid_request' } } }).run(), /without assistant expected error code/);
  await assert.rejects(make(3, { status: 201 }).run(), /legacy conversation payload HTTP 201 expected 400/);
  await assert.rejects(make(4, { status: 201 }).run(), /legacy message payload HTTP 201 expected 400/);
  await assert.rejects(make(5, { status: 200 }).run(), /legacy agent conversation route HTTP 200 expected 404/);
  await assert.rejects(make(6, { status: 200 }).run(), /legacy agent message route HTTP 200 expected 404/);
  await assert.rejects(make(7, { status: 200, headers: {}, json: { status: 'unbound', node_id: null } }).run(), /guard requirement/);
  await assert.rejects(make(8, { status: 200 }).run(), /list history without primary device HTTP 200 expected 409/);
  await assert.rejects(make(9, { status: 400 }).run(), /create history without primary device HTTP 400 expected 409/);
  await assert.rejects(make(11, { status: 200, json: { balance_points: 27 } }).run(), /changed runs or wallet/);
});

test('missing, malformed, duplicate and stale browser guards reject reads and writes without exposing the binding', async () => {
  const current = { id: device };
  const previous = { id: 'node_' + '9'.repeat(48) };
  const other = { id: 'node_' + '7'.repeat(48) };
  const expected = [undefined, '', 'malformed-node', [current.id, current.id], current.id + ', ' + current.id, previous.id, other.id];
  const client = fault => {
    let seen = 0;
    return {
      get seen() { return seen; },
      async call(method, path, body, headers) {
        const step = seen++;
        if (step < expected.length * 2) {
          const value = headers[primaryHeader];
          const want = expected[Math.floor(step / 2)];
          assert.equal(JSON.stringify(value) === JSON.stringify(want), true, 'fixture received different guard');
          const write = (step % 2) === 1;
          assert.equal(method === (write ? 'POST' : 'GET') && path.endsWith('?assistant=gpt'), true);
          assert.equal(Boolean(body?.operation_id), write);
          if (fault === 'leak') return { status: 409, json: { error: { code: 'chat_primary_changed', message: current.id } } };
          return step === fault ? { status: 200 } : { status: 409, json: { error: { code: 'chat_primary_changed' } } };
        }
        assert.equal(method === 'POST' && !body.operation_id && !headers, true);
        return { status: 400, json: { error: { code: 'invalid_chat_request' } } };
      },
    };
  };
  const valid = client();
  await rejectedGuard(valid, previous, current, other);
  assert.equal(valid.seen, 16);
  for (const index of [0, 3, 5, 7, 9, 11, 13]) {
    await assert.rejects(rejectedGuard(client(index), previous, current, other), /guard rejected.*HTTP 200 expected 409/);
  }
  await assert.rejects(rejectedGuard(client('leak'), previous, current, other), /exposed binding information/);
});

test('heartbeat identity and primary flag must agree with the claimed operation', async () => {
  const base = { node_id: device, status: 'online', account_id: account, chat_primary: true };
  assert.equal(heartbeatFields(base, device, true) === account, true);
  for (const changed of [{ account_id: foreign }, { chat_primary: false }, { status: 'paused' }, { node_id: null }]) {
    assert.throws(() => heartbeatFields({ ...base, ...changed }, device, true, account), /heartbeat device/);
  }
  assert.throws(() => noAccountFields({ items: [{ chat_primary: false }] }), /markers leaked/);
  const fields = { operation_id: 'op_1', title };
  const cmd = { request_id: id, account_id: account, assistant: 'gpt', operation: 'create',
    expires_at: new Date(Date.now() + 60000).toISOString(), ...fields };
  commandFields(cmd, account, 'gpt', 'create', fields);
  for (const patch of [{ account_id: foreign }, { assistant: 'gemini' }, { path: 'outside-fixture' }, { expires_at: stamp }]) {
    assert.throws(() => commandFields({ ...cmd, ...patch }, account, 'gpt', 'create', fields), /claimed operation/);
  }
  const node = { account, call: async () => ({ status: 200, headers: { 'cache-control': 'no-store' }, json: cmd }) };
  assert.equal(await claimOperation(node, 'gpt', 'create', fields) === cmd, true);
  await assert.rejects(claimOperation({ ...node, account: foreign }, 'gpt', 'create', fields), /incorrect scope/);
});

test('switch assertion detects a stale write offered to the new device even when the browser receives 409', async () => {
  const make = leak => {
    const next = 'node_' + '8'.repeat(48);
    let binding = device;
    let old = null;
    let offered = false;
    const waiting = [];
    const stale = [];
    const reply = (status, json = {}) => ({ status, headers: {
      'cache-control': 'no-store', [primaryHeader.toLowerCase()]: 'required',
    }, json });
    const changed = () => reply(409, { error: { code: 'chat_primary_changed' } });
    const client = () => ({
      async call(method, path, body, headers) {
        if (path.endsWith('/primary-device')) {
          if (method === 'PUT') {
            binding = body.node_id;
            for (const entry of waiting.splice(0)) entry.finish(changed());
            old.finish(changed());
          }
          return reply(200, { node_id: binding, status: 'available' });
        }
        if (headers[primaryHeader] !== binding) {
          stale.push(method);
          offered ||= leak && method === 'POST';
          return changed();
        }
        return new Promise(finish => waiting.push({ finish, method }));
      },
    });
    const node = nodeId => ({
      id: nodeId, account,
      execute: () => ({ result: { items: [], next_cursor: null } }),
      async call(path) {
        if (path.endsWith('/heartbeat')) return reply(200, {
          node_id: nodeId, status: 'online', account_id: account, chat_primary: binding === nodeId,
        });
        if (path.endsWith('/result')) {
          if (binding !== nodeId) return reply(404);
          const entry = old;
          old = null;
          entry.finish(reply(200, { items: [], next_cursor: null }));
          return reply(204);
        }
        if (binding !== nodeId) return reply(404);
        if (offered) return reply(200);
        if (!waiting.length) return reply(204);
        old = waiting.shift();
        assert.equal(old.method, 'GET');
        return reply(200, { request_id: id, account_id: account, assistant: 'gpt', operation: 'list', limit: 20,
          expires_at: new Date(Date.now() + 60000).toISOString() });
      },
    });
    return { run: () => switchBinding(client(), client(), node(device), node(next), [], 'c_fixture'), stale };
  };
  const valid = make(false);
  await valid.run();
  assert.equal(valid.stale.join(), 'GET,GET,POST,PATCH,POST,DELETE');
  await assert.rejects(make(true).run(), /new device was offered an old-scope operation HTTP 200 expected 204/);
});

test('isolated memory node retains operation receipts before version checks and across a lost reply', () => {
  const node = memoryNode();
  const execute = (operation, body, assistant = 'gpt', tenant = account) =>
    node({ operation, assistant, account_id: tenant, ...body });
  const create = { operation_id: 'create', title };
  const first = execute('create', create).result;
  summaryFields(first, 'gpt', 1, title);
  for (const assistant of assistants.slice(1)) {
    assert.equal(execute('get', { conversation_id: first.id, limit: 10 }, assistant).error.code, 'not_found');
    assert.equal(execute('create', create, assistant).result.assistant, assistant);
  }
  assert.equal(execute('list', { limit: 20 }, 'gpt', foreign).result.items.length, 0);
  const base = { conversation_id: first.id, expected_version: 1 };
  const append = { ...base, operation_id: 'append', messages: [{ role: 'user', content: message }] };
  const unacknowledged = execute('append', append);
  assert.equal(unacknowledged.result.version, 2);
  assert.equal(execute('append', { ...append, operation_id: 'racer' }).error.code, 'version_conflict');
  const recovered = execute('append', append).result;
  assert.equal(recovered.version === unacknowledged.result.version && recovered.id === first.id, true);
  assert.equal(execute('append', { ...append, messages: [{ role: 'user', content: 'different' }] }).error.code, 'operation_conflict');
  const detail = execute('get', { conversation_id: first.id, limit: 10 }).result;
  assert.equal(detail.messages.length === 1 && detail.messages[0].content === message, true);
  const rename = { ...base, expected_version: 2, operation_id: 'rename', title: title + '-edit' };
  const saved = execute('rename', rename).result;
  const replay = execute('rename', rename).result;
  deviceReplay(saved, replay);
  coreReplay(saved, replay, first.id, rename.title);
  assert.equal(execute('rename', { ...rename, title }).error.code, 'operation_conflict');
  const after = execute('get', { conversation_id: first.id, limit: 10 }).result;
  assert.equal(after.version, 3);
  assert.equal(after.messages.length, 1);
  const deletion = { ...base, expected_version: 3, operation_id: 'delete' };
  assert.equal(Object.keys(execute('delete', deletion).result).length, 0);
  assert.equal(Object.keys(execute('delete', deletion).result).length, 0);
  assert.equal(execute('get', { conversation_id: first.id, limit: 10 }).error.code, 'not_found');
});

const savedRename = {
  id: 'c_test', assistant: 'gpt', title, version: 3,
  created_at: '2026-01-01T00:00:00.120Z', updated_at: '2026-01-01T00:00:01.400Z',
};

test('rename replay allows only equivalent Core RFC3339 timestamps, with nanosecond precision', () => {
  const created_at = '2026-01-01T00:00:00.12Z';
  const updated_at = '2026-01-01T00:00:01.4Z';
  for (const changes of [{created_at}, {updated_at}, {created_at, updated_at},
    {created_at: '2026-01-01T08:00:00.120000000+08:00', updated_at: '2025-12-31T19:00:01.4-05:00'}]) {
    const normalized = {...savedRename, ...changes};
    coreReplay(savedRename, normalized, savedRename.id, title);
    assert.throws(() => deviceReplay(savedRename, normalized), /device replay changed/);
  }
  for (const [source, expected] of [['.000Z', 'Z'], ['.123Z', '.123Z'], ['.123000001Z', '.123000001Z']]) {
    const row = {...savedRename, updated_at: '2026-01-01T00:00:01' + source};
    coreReplay(row, {...row, updated_at: '2026-01-01T00:00:01' + expected}, row.id, title);
  }
  for (const field of ['created_at', 'updated_at']) {
    const changed = {...savedRename, [field]: savedRename[field].replace('Z', '000001Z')};
    assert.throws(() => coreReplay(savedRename, changed, savedRename.id, title), /delta_ns=1$/);
  }
});

test('rename replay rejects invalid or reversed times even when both sides agree', () => {
  for (const bad of ['2026-01-01T00:00:01.1234567890Z', '2026-02-29T00:00:01Z', '2026-01-01T24:00:00Z',
    '2026-01-01T00:00:01+24:00', '2026-01-01T00:00:01+01:60', '2026-01-01T00:00:01',
    '2026-01-01T00:00:01.Z', '2026-01-01T00:00:00.119999999Z', '', null, 0]) {
    const row = {...savedRename, updated_at: bad};
    assert.throws(() => coreReplay(row, row, row.id, title), /updated_at/);
  }
});

test('rename replay rejects changed fields and shape without printing private values or unknown keys', () => {
  const invalid = [{id: 'other'}, {assistant: 'general'}, {title: message}, {version: 2}, {version: 4},
    {version: '3'}, {id: [savedRename.id]}, {[message]: title}].map(change => ({...savedRename, ...change}));
  for (const key of Object.keys(savedRename)) {
    const missing = {...savedRename};
    delete missing[key];
    invalid.push(missing);
  }
  const safe = err => ![title, message, savedRename.id].some(value => err.message.includes(value));
  for (const row of invalid) {
    assert.throws(() => deviceReplay(savedRename, row), safe);
    assert.throws(() => coreReplay(savedRename, row, savedRename.id, title), safe);
    assert.throws(() => coreReplay(row, savedRename, savedRename.id, title), safe);
    assert.throws(() => coreReplay(row, row, savedRename.id, title), safe);
  }
});

test('recent feed rejects private canaries, chat items, live credentials and fabricated release timestamps', () => {
  const item = { kind: 'device_session', id: 'aps_' + marker, title: 'LiveTalking', app_id: 'livetalking',
    status: 'STOPPED', release: 'pending', created_at: stamp, updated_at: stamp, stopped_at: stamp };
  const validate = patch => recentPage({ items: [{ ...item, ...patch }], next_cursor: null }, [title, message]);
  assert.equal(validate({}).length, 1);
  assert.equal(validate({ release: 'unconfirmed' }).length, 1);
  assert.equal(validate({ release: 'confirmed', released_at: stamp }).length, 1);
  for (const patch of [{ title }, { title: message }, { kind: 'agent_chat' }, { lease: 'fixture' }, { script: 'fixture' },
    { messages: [] }, { release: 'confirmed' }, { released_at: stamp }, { release: 'unconfirmed', released_at: stamp }]) {
    assert.throws(() => validate(patch), /recent/);
  }
});
