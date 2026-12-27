import { pathToFileURL } from 'node:url';
import { isDeepStrictEqual } from 'node:util';
import { existingJointAccount, invitedAccount, operatorLogin, rejectLegacyChat, runPages } from './api.mjs';
import { approvedMarker, check, cookieName, environment, eventually, expect, finishAudit, primaryHeader, safeFailure, sleep, token } from './common.mjs';
import { launch } from './chromium.mjs';
import { assistants, chatCapability, commandFields, conversations, coreReplay, deviceReplay, gpuCapability, heartbeatFields, memoryNode,
  noAccountFields, poll, primary, privateResponse, recentPage, result, summaryFields } from './p34-assertions.mjs';

const operationID = () => 'op_' + token();
const chat = (assistant = 'gpt', suffix = '') => conversations + suffix + '?assistant=' + assistant;
const recent = '/api/recent?limit=20';
const heartbeat = '/api/node/heartbeat';
const wallet = async account => expect(await account.call('GET', '/api/wallet'), 200, 'wallet snapshot');
const available = async (account, node, status = 'available') => {
  const response = await account.call('GET', primary);
  const value = privateResponse(response, 200, 'read primary status');
  check(response.headers[primaryHeader.toLowerCase()] === 'required', 'read primary status does not announce required guard');
  noAccountFields(value);
  check(value.node_id === (node?.id ?? null) && value.status === status, 'primary device status differs');
};
const bind = async (account, node) => {
  const value = privateResponse(await account.call('PUT', primary, { node_id: node.id }), 200, 'set primary');
  noAccountFields(value);
  check(value.status === 'available' && value.node_id === node.id, 'binding response differs');
};

async function pair(env, owner, peer, devices, pendingFirst = false) {
  const details = { name: 'Synthetic P3-P4 protocol device', platform: 'windows', arch: 'amd64', version: '0.2.0' };
  const start = expect(await env.call('POST', '/api/node/device/start', { body: details }), 201, 'device pairing start');
  noAccountFields(start);
  check(start.verification_uri === env.origin + '/?node=pair' && /^ndev_[a-f0-9]{48}$/.test(start.device_secret) &&
    typeof start.user_code === 'string' && start.user_code.length > 0 && start.interval_seconds === 5 &&
    Date.parse(start.expires_at) > Date.now(), 'device pairing returned invalid metadata');
  const claim = () => env.call('POST', '/api/node/device/poll', { body: { device_secret: start.device_secret } });
  const code = { user_code: start.user_code };
  if (pendingFirst) {
    const pending = expect(await claim(), 200, 'poll before pairing approval');
    check(pending.status === 'pending' && !pending.node_token && !pending.node_id, 'pending pairing exposed a credential');
  }
  const inspected = expect(await owner.call('POST', '/api/nodes/pair/inspect', code), 200, 'review pairing details');
  noAccountFields(inspected);
  check(Object.entries(details).every(([key, value]) => inspected[key] === value) &&
    !inspected.device_secret && !inspected.node_token, 'pairing inspection differs from the requesting device');
  const approved = expect(await owner.call('POST', '/api/nodes/pair/approve', code), 200, 'confirm pairing');
  noAccountFields(approved);
  check(approved.status === 'approved', 'device pairing was not approved');
  expect(await peer.call('POST', '/api/nodes/pair/approve', code), 404, 'different account cannot take over approved pairing');
  if (pendingFirst) await sleep(start.interval_seconds * 1000 + 150);
  const credentials = expect(await claim(), 200, 'claim paired device');
  noAccountFields(credentials);
  check(credentials.status === 'approved' && /^node_[a-f0-9]{48}$/.test(credentials.node_id ?? '') &&
    /^nkey_[a-f0-9]{48}$/.test(credentials.node_token ?? ''), 'missing approved node credential');
  const node = {
    id: credentials.node_id, owner, execute: memoryNode(),
    call: (path, body, headers = {}) => env.call('POST', path, {
      body, headers: { Authorization: 'Bearer ' + credentials.node_token, ...headers },
    }),
  };
  devices.push(node);
  const consumed = expect(await claim(), 200, 'pairing credential is single-use');
  check(consumed.status === 'denied' && !consumed.node_token && !consumed.node_id, 'pairing credential was issued twice');
  const listed = async account => expect(await account.call('GET', '/api/nodes'), 200, 'account device list');
  const own = await listed(owner);
  const others = await listed(peer);
  noAccountFields(own);
  noAccountFields(others);
  check(own.items.some(item => item.id === node.id) && !others.items.some(item => item.id === node.id), 'device ownership differs');
  return node;
}

async function beat(node, enabled, isPrimary, gpu = false) {
  const capabilities = enabled ? [chatCapability] : [];
  if (gpu) capabilities.push(gpuCapability);
  const value = expect(await node.call(heartbeat, { capabilities }), 200, 'simulated node heartbeat');
  if (enabled && isPrimary !== undefined) {
    node.account = heartbeatFields(value, node.id, isPrimary, node.account);
    return node.account;
  }
  noAccountFields(value);
}

export async function claimOperation(node, assistant, operation, fields) {
  return eventually(async () => {
    const response = await node.call(poll, { wait_seconds: 0 });
    if (response.status === 204) return null;
    const cmd = privateResponse(response, 200, 'claim chat command');
    commandFields(cmd, node.account, assistant, operation, fields);
    return cmd;
  }, 'simulated primary did not receive command', 5000);
}

// A rejection is captured immediately so competing requests cannot become
// unhandled promises. Every started request is also drained before cleanup.
function startCall(inFlight, call) {
  const done = call.then(response => ({ response }), error => ({ error }));
  inFlight.push(done);
  return async () => {
    const outcome = await done;
    if (outcome.error) throw outcome.error;
    return outcome.response;
  };
}

async function reconcile(node, cmd, outcome = node.execute(cmd)) {
  const payload = { request_id: cmd.request_id, ...outcome };
  expect(await node.call(result, payload), 204, 'receive device result');
  return payload;
}

function guarded(account, node, method, path, body) {
  return account.call(method, path, body, node ? { [primaryHeader]: node.id } : {});
}

function beginChat(account, node, inFlight, method, path, body) {
  return startCall(inFlight, guarded(account, node, method, path, body));
}

async function relay(account, node, inFlight, { assistant = 'gpt', operation, method, suffix = '', body, fields, status, code }) {
  const finished = beginChat(account, node, inFlight, method, chat(assistant, suffix), body);
  const command = await claimOperation(node, assistant, operation, fields ?? body);
  await reconcile(node, command);
  return privateResponse(await finished(), status, 'browser ' + operation + ' acknowledgement', code);
}

function requireGuardRejection(response, label, devices) {
  const body = expect(response, 409, label, 'chat_primary_changed');
  check(Object.keys(body).length === 1 && Object.keys(body.error).every(key => ['code', 'message'].includes(key)) &&
    devices.every(node => !JSON.stringify(body).includes(node.id)), label + ' exposed binding information');
}

export async function rejectedGuard(account, wrong, correct, foreign) {
  const values = ['', 'malformed-node', [correct.id, correct.id], correct.id + ', ' + correct.id, wrong.id, foreign.id];
  for (const headers of [{}, ...values.map(value => ({ [primaryHeader]: value }))]) {
    const known = [wrong, correct, foreign];
    requireGuardRejection(await account.call('GET', chat(), undefined, headers), 'primary guard rejected for list', known);
    requireGuardRejection(await account.call('POST', chat(), { operation_id: operationID() }, headers),
      'primary guard rejected for create', known);
  }
  expect(await account.call('POST', conversations, { title: 'Synthetic legacy payload' }),
    400, 'illegal legacy payload precedes primary guard even when bound', 'invalid_chat_request');
  expect(await account.call('POST', chat(), { title: 'Synthetic legacy payload' }),
    400, 'illegal legacy payload with assistant also precedes guard', 'invalid_chat_request');
}

export async function switchBinding(reader, chooser, base, swap, inFlight, staleConversation) {
  await available(reader, base);
  const pending = beginChat(reader, base, inFlight, 'GET', chat());
  const old = await claimOperation(base, 'gpt', 'list', { limit: 20 });
  const pendingWrite = beginChat(reader, base, inFlight, 'POST', chat(), { operation_id: operationID() });
  await beat(swap, true, false);
  await available(chooser, base);
  await bind(chooser, swap);
  privateResponse(await pending(), 409, 'old relay cancelled by new host', 'chat_primary_changed');
  privateResponse(await pendingWrite(), 409, 'old queued write cancelled by new host', 'chat_primary_changed');
  await beat(base, true, false);
  await beat(swap, true, true);
  expect(await base.call(result, { request_id: old.request_id, ...base.execute(old) }), 404, 'former host cannot submit receipt');
  for (const [method, path, body] of [
    ['GET', chat(), undefined],
    ['GET', chat('gpt', '/' + staleConversation), undefined],
    ['POST', chat(), { operation_id: operationID() }],
    ['PATCH', chat('gpt', '/' + staleConversation), { operation_id: operationID(), expected_version: 1, title: 'Synthetic stale write' }],
    ['POST', chat('gpt', '/' + staleConversation + '/messages'),
      { operation_id: operationID(), expected_version: 1, messages: [{ role: 'user', content: 'Synthetic stale write' }] }],
    ['DELETE', chat('gpt', '/' + staleConversation), { operation_id: operationID(), expected_version: 1 }],
  ]) {
    const attempt = beginChat(reader, base, inFlight, method, path, body);
    // Probe concurrently. A wrongly enqueued operation can otherwise time out
    // and disappear before the test checks whether Node B could see its payload.
    expect(await swap.call(poll, { wait_seconds: 1 }), 204, 'new device was offered an old-scope operation');
    requireGuardRejection(await attempt(), 'stale browser history operation', [base, swap]);
  }
  expect(await base.call(poll, { wait_seconds: 0 }), 404, 'old device cannot claim after binding changes');
  const blank = await relay(chooser, swap, inFlight, { operation: 'list', method: 'GET', fields: { limit: 20 }, status: 200 });
  check(blank.items?.length === 0 && blank.next_cursor === null, 'new device inherited previous device history');
}

async function storage(env, owner, peer, devices, inFlight, canaries, browserPair) {
  const base = await pair(env, owner, peer, devices, true);
  const swap = await pair(env, owner, peer, devices);
  const foreign = await pair(env, peer, owner, devices);
  const list = (account, node) => guarded(account, node, 'GET', chat());
  const binding = node => ({ node_id: node.id });
  await available(owner, null, 'unbound');
  await beat(base, false);
  expect(await owner.call('PUT', primary, binding(base)), 409, 'reject unconfirmed storage device', 'chat_device_not_eligible');
  expect(await base.call(heartbeat, { capabilities: [chatCapability], account_id: 'e2e_client_supplied' }), 400,
    'heartbeat denies an input account marker');
  const ownerScope = await beat(base, true, false);
  check(await beat(swap, true, false) === ownerScope && await beat(foreign, true, false) !== ownerScope,
    'device ownership did not determine account scope');
  expect(await base.call(poll, { wait_seconds: 0 }), 404, 'non-primary poll before binding');
  expect(await peer.call('PUT', primary, binding(base)), 404, 'reject cross-account primary binding');
  expect(await peer.call('POST', '/api/nodes/' + base.id + '/revoke', {}), 404, 'reject cross-account device revoke');
  await bind(owner, base);
  await bind(peer, foreign);
  await beat(base, true, true);
  await beat(foreign, true, true);
  await rejectedGuard(owner, swap, base, foreign);
  expect(await base.call(poll, { wait_seconds: 0 }), 204, 'request with invalid primary guard entered the relay');
  expect(await owner.call('POST', poll, { wait_seconds: 0 }), 403, 'machine poll rejects browser cookie', 'node_transport_required');
  expect(await base.call(poll, { wait_seconds: 0 }, { 'Sec-Fetch-Site': 'same-origin' }),
    403, 'machine poll rejects browser fetch headers', 'node_transport_required');
  expect(await base.call(poll + '?unexpected=1', { wait_seconds: 0 }), 403, 'machine poll rejects query', 'node_transport_required');
  expect(await base.call(poll, { wait_seconds: 0 }, { Origin: 'https://outside.invalid' }), 403, 'machine poll rejects foreign Origin');
  console.log('PASS synthetic pairing, user confirmation, heartbeat scope and transport boundaries');

  const rows = new Map();
  const sharedID = operationID();
  for (const assistant of assistants) {
    const body = { operation_id: sharedID, title: canaries.title + '-' + assistant };
    const finished = beginChat(owner, base, inFlight, 'POST', chat(assistant), body);
    expect(await swap.call(poll, { wait_seconds: 0 }), 404, 'unbound alternate device cannot claim');
    expect(await foreign.call(poll, { wait_seconds: 0 }), 204, 'foreign primary cannot see owner work');
    const cmd = await claimOperation(base, assistant, 'create', body);
    const saved = base.execute(cmd);
    if (assistant === 'gpt') {
      await bind(owner, base); // Binding the same active device preserves the work already claimed.
      expect(await foreign.call(result, { request_id: cmd.request_id, ...saved }), 404, 'foreign primary cannot submit receipt', 'chat_request_gone');
      expect(await base.call(result, { request_id: cmd.request_id, result: { ...saved.result, assistant: 'gemini' } }),
        400, 'mismatched assistant receipt', 'invalid_chat_result');
      expect(await base.call(poll, { wait_seconds: 0 }), 204, 'a claimed command was not offered twice');
    }
    const receipt = await reconcile(base, cmd, saved);
    if (assistant === 'gpt') expect(await base.call(result, receipt), 404, 'consumed receipt cannot be replayed', 'chat_request_gone');
    const row = summaryFields(privateResponse(await finished(), 201, 'create confirmation'), assistant, 1, body.title);
    check(![...rows.values()].some(previous => previous.id === row.id), 'assistants share a conversation identifier');
    rows.set(assistant, row);
  }
  for (const assistant of assistants) {
    const items = await relay(owner, base, inFlight, { assistant, operation: 'list', method: 'GET', fields: { limit: 20 }, status: 200 });
    check(items.next_cursor === null && items.items?.length === 1 && isDeepStrictEqual(items.items[0], rows.get(assistant)),
      'assistant list exposed another scope or lost its own saved summary');
  }
  const gpt = rows.get('gpt');
  const suffix = '/' + gpt.id;
  const get = (account, node, assistant = 'gpt', status = 200) => relay(account, node, inFlight, {
    assistant, operation: 'get', method: 'GET', suffix, fields: { conversation_id: gpt.id, limit: 10 },
    status, code: status === 404 ? 'not_found' : undefined,
  });
  await get(owner, base, 'gemini', 404);
  await get(peer, foreign, 'gpt', 404);

  const append = text => ({ operation_id: operationID(), expected_version: 1, messages: [{ role: 'user', content: text }] });
  const first = append(canaries.message);
  const second = append(canaries.message + '-parallel');
  const appendPath = suffix + '/messages';
  const appendFields = body => ({ conversation_id: gpt.id, ...body });
  const candidates = new Map([first, second].map(body => [
    body.operation_id, { body, done: beginChat(owner, base, inFlight, 'POST', chat('gpt', appendPath), body) },
  ]));
  // The order depends on which request reached Core first. The first command
  // must match exactly one of the independently generated writes.
  const winnerCmd = await eventually(async () => {
    const response = await base.call(poll, { wait_seconds: 0 });
    return response.status === 204 ? null : privateResponse(response, 200, 'claim competing append');
  }, 'competing append claim', 5000);
  const winner = candidates.get(winnerCmd.operation_id);
  check(winner, 'claimed append is not one of the pending writes');
  const loser = [...candidates.values()].find(entry => entry !== winner);
  commandFields(winnerCmd, base.account, 'gpt', 'append', appendFields(winner.body));
  expect(await base.call(poll, { wait_seconds: 0 }), 204, 'second write waits for first receipt');
  await reconcile(base, winnerCmd);
  const confirmed = summaryFields(privateResponse(await winner.done(), 200, 'first competing append'), 'gpt', 2, gpt.title, gpt.id);
  const loserCmd = await claimOperation(base, 'gpt', 'append', appendFields(loser.body));
  await reconcile(base, loserCmd);
  privateResponse(await loser.done(), 409, 'stale competing append', 'version_conflict');
  const resend = (body, status, code) => relay(owner, base, inFlight, {
    operation: 'append', method: 'POST', suffix: appendPath, body, fields: appendFields(body), status, code,
  });
  check(isDeepStrictEqual(await resend(winner.body, 200), confirmed), 'same operation ID did not return the original success');
  await resend({ ...winner.body, messages: [{ role: 'user', content: canaries.message + '-different' }] }, 409, 'operation_conflict');
  const history = await get(owner, base);
  check(history.messages?.length === 1 && history.messages[0].role === 'user' &&
    history.messages[0].content === winner.body.messages[0].content && history.version === 2, 'concurrency lost or duplicated a message');
  for (const account of [owner, peer]) {
    const recentItems = recentPage(privateResponse(await account.call('GET', recent), 200, 'recent with saved private chat'),
      Object.values(canaries));
    check(!recentItems.some(item => [...rows.values()].some(row => row.id === item.id)), 'recent exposed chat identifiers');
  }

  await beat(base, true, true);
  const rename = { operation_id: operationID(), expected_version: 2, title: canaries.title + '-rename' };
  const uncertain = beginChat(owner, base, inFlight, 'PATCH', chat('gpt', suffix), rename);
  const renameCmd = await claimOperation(base, 'gpt', 'rename', { conversation_id: gpt.id, ...rename });
  const savedWithoutReceipt = base.execute(renameCmd);
  await base.call(heartbeat, { capabilities: [chatCapability] }).then(response =>
    heartbeatFields(expect(response, 200, 'heartbeat before lost receipt'), base.id, true, ownerScope));
  privateResponse(await uncertain(), 504, 'write without settlement receipt remains unconfirmed', 'chat_device_timeout');
  expect(await base.call(result, { request_id: renameCmd.request_id, ...savedWithoutReceipt }),
    404, 'expired receipt rejected', 'chat_request_gone');
  expect(await base.call(poll, { wait_seconds: 0 }), 204, 'write was not automatically replayed');
  const retry = beginChat(owner, base, inFlight, 'PATCH', chat('gpt', suffix), rename);
  const replayCmd = await claimOperation(base, 'gpt', 'rename', { conversation_id: gpt.id, ...rename });
  const replay = base.execute(replayCmd);
  deviceReplay(savedWithoutReceipt.result, replay.result);
  check(isDeepStrictEqual(savedWithoutReceipt, replay), 'device replay changed receipt envelope');
  await reconcile(base, replayCmd, replay);
  coreReplay(replay.result, privateResponse(await retry(), 200, 'rename replay'), gpt.id, rename.title);
  const renamed = summaryFields(await get(owner, base), 'gpt', 3, rename.title, gpt.id);
  check(isDeepStrictEqual(renamed.messages, history.messages), 'rename replay changed stored messages');
  console.log('PASS synthetic four-assistant isolation, version race, same-ID replay and lost receipt recovery');

  await available(owner, base);
  const activePoll = startCall(inFlight, base.call(poll, { wait_seconds: 4 }));
  await eventually(async () => {
    const response = await base.call(poll, { wait_seconds: 0 });
    if (response.status === 204) return null;
    expect(response, 409, 'duplicate simultaneous poll', 'chat_poll_active');
    return true;
  }, 'first long poll registration', 3000);
  expect(await activePoll(), 204, 'idle long poll completes');

  noAccountFields(expect(await base.call('/api/node/pause', {}), 200, 'pause simulated client'));
  await beat(base, true);
  await available(owner, base, 'paused');
  expect(await list(owner, base), 503, 'paused history does not return a false empty list', 'chat_device_unavailable');
  expect(await base.call(poll, { wait_seconds: 0 }), 503, 'paused host cannot poll', 'chat_device_unavailable');
  noAccountFields(expect(await base.call('/api/node/resume', {}), 200, 'resume simulated client'));
  await available(owner, base, 'offline');
  await beat(base, true, true);
  await beat(base, false);
  await available(owner, base, 'disabled');
  expect(await list(owner, base), 503, 'disabled history rejected', 'chat_device_unavailable');
  await beat(base, true, true);
  await eventually(async () => {
    const status = privateResponse(await owner.call('GET', primary), 200, 'wait for heartbeat to expire');
    return status.node_id === base.id && status.status === 'offline';
  }, 'actual heartbeat expiry', 51000);
  expect(await list(owner, base), 503, 'offline history rejected', 'chat_device_unavailable');
  await beat(base, true, true);
  summaryFields(await get(owner, base), 'gpt', 3, rename.title, gpt.id);

  const [reader, chooser] = browserPair ?? [owner, owner];
  await switchBinding(reader, chooser, base, swap, inFlight, gpt.id);
  if (browserPair) console.log('PASS two real Chromium contexts: prior-device reads and writes declined before relay after rebind');
  const expiredRequest = 'chreq_' + '0'.repeat(48);
  await bind(owner, base);
  await beat(base, true, true);
  summaryFields(await get(owner, base), 'gpt', 3, rename.title, gpt.id);
  expect(await owner.call('POST', '/api/nodes/' + base.id + '/revoke', {}), 204, 'revoke active primary credential');
  base.revoked = true;
  await available(owner, base, 'revoked');
  expect(await list(owner, base), 503, 'revoked history rejected', 'chat_device_unavailable');
  expect(await base.call(poll, { wait_seconds: 0 }), 401, 'revoked credential cannot rejoin relay', 'node_authentication_required');
  expect(await base.call(result, { request_id: expiredRequest, result: { items: [], next_cursor: null } }),
    401, 'revoked credential cannot submit receipt', 'node_authentication_required');

  const repaired = await pair(env, owner, peer, devices);
  repaired.execute = base.execute; // Deliberate in-memory same-machine simulation.
  check(await beat(repaired, true, false) === ownerScope && repaired.id !== base.id, 're-pairing changed stable account identity');
  await bind(owner, repaired);
  await beat(repaired, true, true);
  summaryFields(await get(owner, repaired), 'gpt', 3, rename.title, gpt.id);
  const deletion = { operation_id: operationID(), expected_version: 3 };
  for (let attempt = 0; attempt < 2; attempt++) await relay(owner, repaired, inFlight, {
    operation: 'delete', method: 'DELETE', suffix, body: deletion, fields: { conversation_id: gpt.id, ...deletion }, status: 204,
  });
  await get(owner, repaired, 'gpt', 404);
  expect(await owner.call('DELETE', primary), 204, 'unbind primary');
  expect(await owner.call('DELETE', primary), 204, 'repeat unbind');
  await available(owner, null, 'unbound');
  expect(await list(owner, repaired), 409, 'history inaccessible after unbind even with previous guard', 'chat_primary_required');
  console.log('PASS synthetic pause, real relay heartbeat expiry, recovery, swap, revoke, re-pair and deletion');
  return repaired;
}

async function mediaHistory(owner, peer, node, canaries) {
  const privateCanaries = Object.values(canaries);
  const feed = async account => recentPage(privateResponse(await account.call('GET', recent), 200, 'read recent summary'), privateCanaries);
  await feed(owner);
  const beforeWallet = await wallet(owner);
  const beforeRuns = await runPages(owner.call);
  await beat(node, true, false, true);
  const created = expect(await owner.call('POST', '/api/apps/livetalking/sessions', { node_id: node.id }, { 'Idempotency-Key': token() }),
    201, 'reserve synthetic media session');
  check(/^aps_[a-f0-9]{32}$/.test(created.id ?? ''), 'invalid device session ID');
  const path = '/api/app-sessions/' + created.id;
  const nodePath = '/api/node/session/' + created.id;
  try {
    const claim = expect(await node.call('/api/node/session/claim', {}), 200, 'simulated media claim');
    check(claim.session_id === created.id && typeof claim.lease === 'string' && claim.lease.length, 'media claim scope mismatch');
    const leased = { 'Node-Lease': claim.lease };
    const stop = () => owner.call('POST', path + '/stop', {});
    expect(await node.call(nodePath + '/ready', {}, leased), 204, 'simulated media ready');
    expect(await peer.call('GET', path), 404, 'foreign session status rejected');
    expect(await peer.call('POST', path + '/stop', {}), 404, 'foreign session control rejected');
    expect(await owner.call('GET', '/api/runs/' + created.id), 404, 'device summary is not ordinary run detail');
    expect(await stop(), 200, 'stop claimed session before release receipt');
    const read = async () => (await feed(owner)).find(item => item.id === created.id);
    const pending = await eventually(async () => {
      const item = await read();
      return item?.status === 'STOPPED' && item.release === 'pending' && item;
    }, 'pending release summary');
    check(pending.kind === 'device_session' && Number.isFinite(Date.parse(pending.started_at)) &&
      Number.isFinite(Date.parse(pending.stopped_at)) && !('released_at' in pending), 'pending summary fabricated release');
    check(isDeepStrictEqual(pending, await read()) && !(await feed(peer)).some(item => item.id === created.id),
      'summary read changed state or leaked across accounts');
    // Let the lease window elapse without an end receipt. Repeated read-only
    // probes may see the pending state before the broker reports lost proof.
    const unknown = await eventually(async () => {
      const item = await read();
      return item?.release === 'unconfirmed' && item;
    }, 'unconfirmed release after missing device receipt', 30000);
    check(unknown.status === 'STOPPED' && unknown.started_at === pending.started_at &&
      unknown.stopped_at === pending.stopped_at && !('released_at' in unknown) &&
      isDeepStrictEqual(unknown, await read()), 'unconfirmed release summary changed timestamps or fabricated release');
    check(isDeepStrictEqual(beforeWallet, await wallet(owner)) && isDeepStrictEqual(beforeRuns, await runPages(owner.call)),
      'summary reads or simulated media altered ordinary runs or balances');
    console.log('PASS synthetic LiveTalking summary is read-only, tenant-scoped, privacy filtered and release remains unconfirmed');
  } finally {
    await owner.call('POST', path + '/stop', {});
  }
}

export async function browserAccount(browser, env, account) {
  const context = await browser.context();
  const page = await context.page();
  await page.goto('/api/capabilities');
  const set = await page.cdp('Network.setCookie', {
    name: cookieName, value: account.cookie.slice(cookieName.length + 1), url: env.origin + '/',
    path: '/', secure: true, httpOnly: true, sameSite: 'Lax',
  });
  check(set.success, 'could not initialize isolated browser session');
  const call = async (method, path, body, headers = {}) => {
    const response = await page.evaluate(`(async () => {
      const options = ${JSON.stringify({ method, headers: { ...(body === undefined ? {} : { 'Content-Type': 'application/json' }), ...headers },
        ...(body === undefined ? {} : { body: JSON.stringify(body) }), redirect: 'error' })};
      const response = await fetch(${JSON.stringify(path)}, options);
      return {status: response.status, headers: {
        'cache-control': response.headers.get('cache-control'),
        'x-chat-primary-device': response.headers.get('x-chat-primary-device'),
      }, json: response.status === 204 ? null : await response.json()};
    })()`);
    check(response, 'browser protocol request failed');
    return response;
  };
  const identity = expect(await call('GET', '/api/session'), 200, 'browser context current account');
  check(identity.tenant_id === account.session.tenant_id, 'browser context opened under a different account');
  return { call, dispose: () => context.dispose() };
}

async function syntheticProtocol(env, browserSwitch = false) {
  const sessions = [];
  const devices = [];
  const inFlight = [];
  const browserPair = browserSwitch ? [] : undefined;
  let browser;
  try {
    const operator = await operatorLogin(env);
    sessions.push(operator);
    const owner = await invitedAccount(env, operator, 'joint-owner');
    sessions.push(owner);
    const peer = await invitedAccount(env, operator, 'joint-peer');
    sessions.push(peer);
    check(owner.session.tenant_id !== peer.session.tenant_id, 'invite accounts share a tenant');
    if (browserSwitch) {
      const independent = await existingJointAccount(env, 'joint-owner');
      sessions.push(independent);
      check(independent.session.tenant_id === owner.session.tenant_id && independent.cookie !== owner.cookie,
        'two-browser scenario needs distinct sessions for the same account');
      browser = await launch(env);
      browserPair.push(await browserAccount(browser, env, owner));
      browserPair.push(await browserAccount(browser, env, independent));
    }
    const canaries = { title: 'p34-title-' + token(), message: 'p34-message-' + token() };
    await rejectLegacyChat(env, owner);
    const node = await storage(env, owner, peer, devices, inFlight, canaries, browserPair);
    await mediaHistory(owner, peer, node, canaries);
    // Run last so a gateway that strips this header still exposes all earlier evidence.
    expect(await node.call(poll, { wait_seconds: 0 }, { 'Node-Lease': 'synthetic-lease' }), 403,
      'gateway preserves forbidden Node-Lease for Core rejection', 'node_transport_required');
  } finally {
    const cleanup = await Promise.allSettled([
      ...devices.filter(node => !node.revoked).map(node => node.owner.call('POST', '/api/nodes/' + node.id + '/revoke', {})
        .then(response => expect(response, 204, 'cleanup synthetic device'))),
      ...inFlight,
    ]);
    const discarded = await Promise.allSettled(sessions.map(account => account.call('DELETE', '/api/session')
      .then(response => expect(response, 204, 'cleanup synthetic session'))));
    for (const item of [...cleanup, ...discarded]) if (item.status === 'rejected') safeFailure(item.reason);
    if (browser) {
      try {
        for (const context of browserPair) await context.dispose();
        const { forbidden, deniedProxy } = browser.traffic();
        check(forbidden === 0 && deniedProxy === 0, 'two-browser case attempted a forbidden request');
      } finally {
        await browser.close();
      }
    }
  }
}

async function main(args) {
  const [mode, markerFlag, marker, webFlag, webProfile] = args;
  check(['protocol', 'browser-switch', 'windows-preflight'].includes(mode) && markerFlag === '--instance' &&
    (args.length === 3 || (args.length === 5 && webFlag === '--web-profile')),
  'usage: node p34.mjs protocol|browser-switch|windows-preflight --instance MARKER [--web-profile MANAGED_BASENAME]');
  const env = await environment({
    marker: approvedMarker(marker), webProfile, needWeb: mode !== 'protocol', requestTimeout: 26000,
  });
  try {
    check(env.capabilities.public_registration_available, 'joint acceptance requires invite registration');
    if (mode !== 'protocol') {
      const page = await env.call('GET', '/');
      expect(page, 200, 'managed Web homepage');
      check(/^text\/html\b/i.test(page.headers['content-type'] ?? ''), 'managed Web homepage is not HTML');
    }
    if (mode === 'windows-preflight') console.log('PASS Windows acceptance environment preflight only; device and browser steps remain pending');
    else await syntheticProtocol(env, mode === 'browser-switch');
  } finally {
    await finishAudit(env);
    console.log('NOT VERIFIED real Windows, DPAPI, browser product paths, real audio/video or production');
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  await main(process.argv.slice(2)).catch(safeFailure);
}
