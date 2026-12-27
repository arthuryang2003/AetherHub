import {
  check, environment, eventually, expect, extractCookie, finishAudit, mailbox, mailCode, safeFailure,
  primaryHeader, sessionFields, sleep, syntheticAddress, token,
} from './common.mjs';
import { pathToFileURL } from 'node:url';

export const authStart = '/api/auth/email/start';
export const authVerify = '/api/auth/email/verify';
export const runList = '/api/runs?limit=20';

function noStore(response) {
  check(/(?:^|,)\s*no-store\s*(?:,|$)/i.test(response.headers['cache-control'] ?? ''), 'credential response missing no-store');
  return response;
}

async function startChallenge(env, email) {
  let response;
  for (let attempt = 0; attempt <= 2; attempt++) {
    response = noStore(await env.call('POST', authStart, { body: { email } }));
    if (response.status !== 429 || attempt === 2) break;
    expect(response, 429, 'email start throttle', 'email_rate_limited');
    const seconds = Number(response.headers['retry-after']);
    check(Number.isInteger(seconds) && seconds >= 1 && seconds <= 3600, 'invalid email start Retry-After');
    console.log('INFO email start throttled; waiting ' + seconds + ' seconds from Retry-After');
    await sleep(seconds * 1000 + 250);
  }
  const challenge = expect(response, 202, 'email start');
  check(/^ech_[a-f0-9]{48}$/.test(challenge?.challenge_id ?? '') && challenge.expires_in === 600 &&
    challenge.resend_after === 60 && challenge.delivery === 'accepted' && Object.keys(challenge).length === 4,
    'uniform Mailpit email start response fields');
  return challenge;
}

export async function requestCode(env, role) {
  const old = new Set((await mailbox(env, role)).map(message => message.ID));
  const email = syntheticAddress(env, role);
  const challenge = await startChallenge(env, email);
  return { email, challenge_id: challenge.challenge_id, code: (await mailCode(env, role, old)).code };
}

function signed(env, cookie) {
  return (method, path, body, headers = {}) => env.call(method, path, { body, headers: { Cookie: cookie, ...headers } });
}

async function login(env, role, points, invite) {
  const body = await requestCode(env, role);
  if (invite !== undefined) body.invite_code = invite;
  return verifiedAccount(env, await env.call('POST', authVerify, { body }), false, points);
}

function verifiedAccount(env, response, first, points) {
  const session = expect(noStore(response), 200, 'verify email');
  sessionFields(session, points);
  check(session.new_account === first, 'new_account mismatch');
  const cookie = extractCookie(response);
  return { session, cookie, call: signed(env, cookie) };
}

const ownerInvites = '/api/owner/invites';
const windows = '/api/node/downloads/windows';

export const operatorLogin = (env, invite) => login(env, 'operator', undefined, invite);

export async function issueInvite(operator) {
  const issued = expect(noStore(await operator.call('POST', ownerInvites, {})), 201, 'operator invite issuance');
  const expires = Date.parse(issued?.expires_at);
  const ttl = expires - Date.now();
  check(/^inv_[a-f0-9]{48}$/.test(issued?.code ?? '') && ttl > 23 * 3600000 && ttl <= 24 * 3600000 + 5000,
    'issuer returned invalid invite shape or 24-hour lifetime');
  return { code: issued.code, expires };
}

function rejectedVerify(response, status, label, code) {
  const body = expect(noStore(response), status, label, code);
  check(!response.headers['set-cookie']?.length && body?.tenant_id === undefined &&
    body?.new_account === undefined && body?.balance_points === undefined, 'rejected verification returned account or session data');
}

function verify(env, payload, invite) {
  const body = invite === undefined ? payload : { ...payload, invite_code: invite };
  return env.call('POST', authVerify, { body });
}

const incorrectCode = code => code === '000000' ? '000001' : '000000';

export async function anonymousWindows(env) {
  const directory = expect(noStore(await env.call('GET', '/api/node/downloads')), 200, 'anonymous Windows directory');
  check(directory?.internal_test_only === true && Array.isArray(directory.downloads) &&
    directory.downloads.length === 0 && Object.keys(directory).length === 2, 'anonymous Windows release metadata or missing internal-test flag');
  for (const [method, path] of [['GET', windows], ['GET', windows + '/terms'], ['POST', windows + '/consent']]) {
    const response = noStore(await env.call(method, path, { body: method === 'POST' ? {
      accepted: true, version: '2.0.0', sha256: '0'.repeat(64), terms_version: 'e2e',
      terms_sha256: '1'.repeat(64), manifest_sha256: '2'.repeat(64),
    } : undefined }));
    const body = expect(response, 401, 'anonymous Windows ' + method + ' ' + path);
    check(body?.error && Object.keys(body).length === 1 && !response.headers['content-disposition'] &&
      !response.headers.location && !response.headers['set-cookie'], 'anonymous Windows response leaked release, file or credentials');
  }
}

function viewWallet(call) {
  return call('GET', '/api/wallet').then(response => expect(response, 200, 'wallet'));
}

function walletPoints(wallet, points) {
  check(wallet?.balance_points === points && wallet.available_points === points && wallet.held_points === 0 &&
    wallet.unit === 'points' && Array.isArray(wallet.items), 'wallet points, holds or ledger');
}

function initialCredit(wallet) {
  const credits = wallet.items.filter(item => item.type === 'credit');
  check(credits.length === 1 && credits[0].amount_points === 30, 'exactly one initial 30-point credit');
}

export async function concurrentVerification(env, operator) {
  const invite = (await issueInvite(operator)).code;
  const passwordCredentials = { username: 'e2e-' + env.run.slice(0, 24), password: 'e2e-synthetic-' + token() };
  for (const body of [passwordCredentials, { ...passwordCredentials, invite_code: invite }]) {
    const result = await env.call('POST', '/api/register', { body });
    expect(result, 404, 'password registration disabled');
    check(!result.headers['set-cookie']?.length, 'password registration set a cookie');
  }
  expect(await env.call('POST', '/api/session', { body: passwordCredentials }), 404, 'password sign-in disabled');
  const payload = await requestCode(env, 'race');
  await cooldown(env, 'race');
  rejectedVerify(await verify(env, { ...payload, code: incorrectCode(payload.code) }), 400, 'email code checked before invite', 'invalid_code');
  rejectedVerify(await verify(env, payload), 400, 'new email without invite', 'invite_required');
  const unknown = 'inv_' + (invite.startsWith('inv_0') ? '1' : '0').repeat(48);
  rejectedVerify(await verify(env, payload, unknown), 400, 'new email with unknown invite', 'invalid_invite');
  const results = await Promise.all(Array.from({ length: 20 }, () => verify(env, payload, invite)));
  const successes = results.filter(result => result.status === 200);
  check(successes.length === 1, '20-way verification must have exactly one success (observed ' + successes.length + ')');
  for (const result of results.filter(r => r.status !== 200)) {
    rejectedVerify(result, 409, 'second concurrent verification', 'challenge_used');
  }
  rejectedVerify(await verify(env, payload, invite), 409, 'replay of successful code', 'challenge_used');
  const account = verifiedAccount(env, successes[0], true, 30);
  await newWallet(account);
  return account;
}

async function newWallet(account) {
  const wallet = await viewWallet(account.call);
  walletPoints(wallet, 30);
  initialCredit(wallet);
  check(wallet.items.length === 1, 'new account ledger must contain only its initial credit');
}

export async function inviteRace(env, operator) {
  const shared = (await issueInvite(operator)).code;
  let requestA = await requestCode(env, 'invite-peer-a');
  const firstReceived = Date.now();
  const requestB = await requestCode(env, 'invite-peer-b');
  if (Date.now() - firstReceived >= 8 * 60000) requestA = await requestCode(env, 'invite-peer-a');
  const payloads = [requestA, requestB];
  const results = await Promise.all(payloads.map(payload => verify(env, payload, shared)));
  const winners = results.flatMap((result, index) => result.status === 200 ? [index] : []);
  check(winners.length === 1, 'shared invite must admit exactly one of two emails (observed ' + winners.length + ')');
  const winning = winners[0];
  const losing = 1 - winning;
  const winner = verifiedAccount(env, results[winning], true, 30);
  rejectedVerify(results[losing], 400, 'shared invite losing email', 'invalid_invite');
  rejectedVerify(await verify(env, payloads[losing], shared), 400, 'used invite retry', 'invalid_invite');
  const replacement = (await issueInvite(operator)).code;
  const loser = verifiedAccount(env, await verify(env, payloads[losing], replacement), true, 30);
  check(winner.session.tenant_id !== loser.session.tenant_id, 'shared-invite retry mapped to the winner tenant');
  await newWallet(winner);
  await newWallet(loser);
  await logout(env, loser);
  return { ...winner, role: winning === 0 ? 'invite-peer-a' : 'invite-peer-b' };
}

async function lockout(env) {
  const payload = await requestCode(env, 'locked');
  const wrongCode = incorrectCode(payload.code);
  for (let attempt = 1; attempt <= 5; attempt++) {
    const result = await env.call('POST', authVerify, { body: { ...payload, code: wrongCode } });
    expect(result, 400, 'wrong-code attempt ' + attempt, 'invalid_code');
    check(!result.headers['set-cookie']?.length, 'wrong code set a cookie');
  }
  expect(await env.call('POST', authVerify, { body: payload }), 400, 'correct code after five errors', 'code_expired');
}

async function cooldown(env, role) {
  const response = await env.call('POST', authStart, { body: { email: syntheticAddress(env, role) } });
  expect(response, 429, 'email resend cooldown', 'email_rate_limited');
  check(/^[1-9][0-9]*$/.test(response.headers['retry-after'] ?? '') &&
    Number(response.headers['retry-after']) <= 60, 'email cooldown Retry-After');
}

async function sessionCycle(env, account) {
  expect(await env.call('GET', '/api/session'), 401, 'anonymous session');
  const before = expect(noStore(await account.call('GET', '/api/session')), 200, 'restore cookie');
  sessionFields(before, 30);
  check(before.tenant_id === account.session.tenant_id, 'restored tenant changed');
  expect(await account.call('POST', '/api/session/refresh', undefined, {
    Origin: 'https://cross-origin.example.test',
  }), 403, 'foreign Origin renewal');
  await sleep(1100); // Session expiry is exposed at whole-second precision.
  const refresh = await account.call('POST', '/api/session/refresh');
  const after = expect(noStore(refresh), 200, 'renew session with empty body');
  sessionFields(after, 30);
  check(after.tenant_id === before.tenant_id && Date.parse(after.expires_at) > Date.parse(before.expires_at) &&
    extractCookie(refresh) === account.cookie, 'refresh did not extend the original session');
}

async function logout(env, account) {
  const result = await account.call('DELETE', '/api/session');
  expect(noStore(result), 204, 'logout');
  check(result.headers['set-cookie']?.some(cookie =>
    cookie.startsWith('__Host-aetherhub_session=') && /;\s*Max-Age=0\b/i.test(cookie)), 'logout did not clear cookie');
  expect(await signed(env, account.cookie)('GET', '/api/session'), 401, 'old cookie after logout');
}

export async function invitedAccount(env, operator, role) {
  const invite = (await issueInvite(operator)).code;
  const payload = await requestCode(env, role);
  rejectedVerify(await verify(env, payload), 400, 'new joint account requires an invite', 'invite_required');
  const account = verifiedAccount(env, await verify(env, payload, invite), true, 30);
  await newWallet(account);
  return account;
}

export const existingJointAccount = (env, role) => login(env, role, 30);

async function recommendation(account) {
  const { call } = account;
  const before = await viewWallet(call);
  const oldRuns = expect(await call('GET', runList), 200, 'runs before recommend');
  const catalog = expect(await call('GET', '/api/apps'), 200, 'public catalog');
  const ids = new Set(catalog.items.map(item => item.id));
  check(ids.has('livetalking'), 'public catalog missing livetalking');
  const result = expect(await call('POST', '/api/assist/recommend', { query: '我要做数字人直播和语音播报' }),
    200, 'recommendation for digital presenter');
  check(Array.isArray(result?.candidates) && result.candidates.length <= 3 &&
    ((result.match === 'exact' && result.candidates.length === 1) ||
      (result.match === 'choices' && result.candidates.length >= 2)),
    'recommendation must return an exact match or up to three choices');
  const candidates = new Set();
  for (const entry of result.candidates) {
    check(ids.has(entry.app_id) && entry.app_id !== 'digital-human' && !candidates.has(entry.app_id) &&
      typeof entry.reason === 'string' && entry.reason.trim() && entry.prefill &&
      !Array.isArray(entry.prefill) && typeof entry.prefill === 'object' &&
      Object.entries(entry.prefill).every(([key, value]) =>
        ['product', 'script'].includes(key) && typeof value === 'string'), 'invalid public recommendation candidate');
    candidates.add(entry.app_id);
  }
  check(candidates.has('livetalking'), 'digital presenter recommendation omitted livetalking');
  const noMatch = expect(await call('POST', '/api/assist/recommend', { query: 'zzqx 000000' }), 200, 'unmatched recommendation');
  check(noMatch?.match === 'none' && Array.isArray(noMatch.candidates) && !noMatch.candidates.length, 'unmatched recommendation shape');
  check(JSON.stringify(oldRuns) === JSON.stringify(expect(await call('GET', runList), 200, 'runs after recommend')) &&
    JSON.stringify(before) === JSON.stringify(await viewWallet(call)), 'recommendation started a run or changed the ledger');
}

async function cpuWorkflow(account, { appId, name, config, expectedSource, expectedText }) {
  const key = token();
  const instance = expect(await account.call('POST', '/api/instances', {
    app_id: appId, name, config,
  }), 201, 'create ' + appId + ' instance');
  const submitted = expect(await account.call('POST', '/api/runs', {
    instance_id: instance.id, budget_points: 0, permissions: [], mode: 'copy',
  }, { 'Idempotency-Key': key }), 201, 'submit free ' + appId + ' run');
  check(typeof submitted.id === 'string' && submitted.id.length > 0, 'missing ' + appId + ' run ID');
  const path = '/api/runs/' + encodeURIComponent(submitted.id);
  const detail = await eventually(async () => {
    const result = expect(await account.call('GET', path), 200, 'poll ' + appId + ' run');
    return ['SUCCEEDED', 'FAILED', 'STOPPED', 'CANCELED'].includes(result.status) ? result : null;
  }, appId + ' terminal state', 30000);
  check(detail.status === 'SUCCEEDED', appId + ' terminal state differs from expected SUCCEEDED');
  check(detail.spent_points === 0 && detail.result?.source === expectedSource &&
    typeof detail.result.text === 'string' && detail.result.text.trim() &&
    (!expectedText || detail.result.text.includes(expectedText)), appId + ' real output and zero-point spend');
  check(detail.config?.product === config.product && detail.config.script === config.script, 'original ' + appId + ' config missing');
  return { path, detail, key };
}

function template(account, product) {
  return cpuWorkflow(account, {
    appId: 'copywriter',
    name: 'E2E 商品文案',
    config: { product, script: '写一段简短、易读的商品介绍' },
    expectedSource: 'template',
    expectedText: product,
  });
}

export async function runPages(call, limit = 20) {
  const rows = [];
  const ids = new Set(), cursors = new Set();
  let cursor;
  do {
    const url = '/api/runs?limit=' + limit + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '');
    const page = expect(await call('GET', url), 200, 'run history page');
    check(Array.isArray(page?.items) && page.items.length <= limit &&
      (page.next_cursor === null || (typeof page.next_cursor === 'string' && page.next_cursor.trim().length > 0)),
      'run history page shape or ignored limit');
    for (const row of page.items) {
      check(typeof row.id === 'string' && row.id && Number.isFinite(Date.parse(row.updated_at)) &&
        typeof row.status === 'string' && typeof row.app_id === 'string' &&
        Number.isInteger(row.budget_points) && Number.isInteger(row.spent_points) &&
        !('config' in row) && !('result' in row) && !ids.has(row.id), 'run summary shape or duplicate id');
      const last = rows.at(-1);
      if (last) {
        const a = runTime(last.updated_at), b = runTime(row.updated_at);
        check(a > b || (a === b && last.id < row.id), 'run history updated_at desc then id asc');
      }
      rows.push(row);
      ids.add(row.id);
    }
    cursor = page.next_cursor;
    if (cursor) {
      check(page.items.length === limit && !cursors.has(cursor) && cursors.size < 100, 'nonadvancing run history cursor');
      cursors.add(cursor);
    }
  } while (cursor);
  return rows;
}

async function readOnlyRecovery(owner, foreign, success) {
  const path = '/api/runs/by-idempotency-key';
  const headers = { 'Idempotency-Key': success.key };
  const before = await viewWallet(owner.call);
  const rows = await runPages(owner.call);
  expect(await owner.call('GET', path), 400, 'lookup without a key', 'idempotency_key_required');
  expect(await owner.call('GET', path, undefined, { 'Idempotency-Key': token() }), 404, 'lookup for a missing key');
  if (foreign) expect(await foreign.call('GET', path, undefined, headers), 404, 'foreign idempotency-key lookup');
  for (let repeat = 0; repeat < 2; repeat++) {
    const recovered = expect(await owner.call('GET', path, undefined, headers), 200, 'lookup by original key');
    check(recovered.id === success.detail.id && JSON.stringify(recovered.config) === JSON.stringify(success.detail.config) &&
      JSON.stringify(recovered.result) === JSON.stringify(success.detail.result), 'lookup did not return original run detail');
  }
  check(JSON.stringify(rows) === JSON.stringify(await runPages(owner.call)) &&
    JSON.stringify(before) === JSON.stringify(await viewWallet(owner.call)), 'read-only recovery changed runs or wallet');
}

// Preserve RFC3339 sub-millisecond ordering when comparing database timestamps.
function runTime(value) {
  const fraction = /\.(\d+)(?=Z|[+-]\d\d:\d\d$)/.exec(value)?.[1] ?? '';
  return BigInt(Date.parse(value)) * 1000000n + BigInt(fraction.padEnd(9, '0').slice(3, 9) || '0');
}

async function deviceAndModels(env, owner, foreign) {
  const model = expect(await owner.call('POST', '/api/model-services', {
    name: 'E2E disabled model', provider_kind: 'hops', api_key: 'synthetic-e2e-' + token(), enabled: false,
  }), 201, 'save disabled synthetic model metadata');
  const modelId = model?.id;
  check(typeof modelId === 'string' && modelId.startsWith('ms_'), 'personal model ID');
  const path = '/api/model-services/' + encodeURIComponent(modelId);
  expect(await owner.call('GET', path), 200, 'own model');
  expect(await foreign.call('GET', path), 404, 'foreign model lookup');
  const models = expect(await foreign.call('GET', '/api/model-services'), 200, 'foreign model list');
  check(Array.isArray(models?.items) && !models.items.some(item => item.id === modelId), 'model list leaks other account');

  const device = { name: 'E2E synthetic unstarted device', platform: 'windows', arch: 'amd64', version: '2.0.0' };
  expect(await owner.call('POST', '/api/node/device/start', device), 403, 'machine path rejects browser cookie', 'node_transport_required');
  const pairing = expect(await env.call('POST', '/api/node/device/start', { body: device }), 201, 'start synthetic device pairing');
  expect(await owner.call('POST', '/api/nodes/pair/approve', { user_code: pairing.user_code }), 200, 'approve own synthetic device');
  const node = expect(await env.call('POST', '/api/node/device/poll', {
    body: { device_secret: pairing.device_secret },
  }), 200, 'claim synthetic pairing');
  check(node?.status === 'approved' && typeof node.node_id === 'string' && node.node_id.length > 0, 'synthetic device not claimed');
  const readNodes = async account => expect(await account.call('GET', '/api/nodes'), 200, 'device list').items;
  check((await readNodes(owner)).some(item => item.id === node.node_id) &&
    !(await readNodes(foreign)).some(item => item.id === node.node_id), 'node list crossed account boundaries');
  expect(await foreign.call('GET', '/api/nodes/' + encodeURIComponent(node.node_id) + '/tasks'), 404, 'foreign node task lookup');
}

export async function rejectLegacyChat(env, account) {
  const marker = 'e2e-chat-' + env.run;
  const key = { 'Idempotency-Key': token() };
  const legacy = '/api/chat/conversations';
  const agent = '/api/chat/agents/gpt/conversations';
  const query = '?assistant=gpt';
  const wallet = await viewWallet(account.call);
  const runs = await runPages(account.call);

  // Original browser payload, prior to the assistant query parameter.
  expect(await account.call('POST', legacy, { title: marker + '-legacy-title' }),
    400, 'original legacy conversation payload without assistant', 'invalid_chat_request');

  // These paths now route to primary-device history in email-cookie mode.
  // Select a valid assistant so the legacy payload itself must fail validation.
  expect(await account.call('POST', legacy + query, { title: marker + '-legacy-title' }, key),
    400, 'legacy conversation payload', 'invalid_chat_request');
  expect(await account.call('POST', legacy + '/chat_' + env.run + '/messages' + query,
    { text: marker + '-legacy-body', provider: 'hops' }, key), 400, 'legacy message payload', 'invalid_chat_request');

  const ref = { service_id: 'ms_' + env.run, model_id: 'mm_' + env.run, revision: 1 };
  expect(await account.call('POST', agent, { title: marker + '-agent-title', model: ref }, key), 404, 'legacy agent conversation route');
  expect(await account.call('POST', agent + '/ac_' + env.run + '/messages',
    { content: marker + '-agent-body', model: ref, consent: true }, key), 404, 'legacy agent message route');

  const primary = await account.call('GET', '/api/chat/primary-device');
  const device = expect(primary, 200, 'primary device status');
  check(primary.headers[primaryHeader.toLowerCase()] === 'required', 'primary device response is missing the guard requirement');
  check(device?.status === 'unbound' && device.node_id === null, 'synthetic account unexpectedly has a primary device');
  expect(await account.call('GET', legacy + query), 409, 'list history without primary device', 'chat_primary_required');
  expect(await account.call('POST', legacy + query, { operation_id: 'op_' + env.run, title: marker }),
    409, 'create history without primary device', 'chat_primary_required');
  check(JSON.stringify(await runPages(account.call)) === JSON.stringify(runs) &&
    JSON.stringify(await viewWallet(account.call)) === JSON.stringify(wallet), 'chat boundary requests changed runs or wallet');
  console.log('NOT VERIFIED desktop history persistence and platform database content audit');
}

export async function closedRegistration(env) {
  check(!env.capabilities.public_registration_available, 'registration-close test requires signup disabled');
  const known = await requestCode(env, 'operator');
  const operator = verifiedAccount(env, await verify(env, known), false);
  const email = syntheticAddress(env, 'closed-new');
  check(!(await mailbox(env, 'closed-new')).length, 'closed-registration unknown mailbox must start empty');
  const unknown = await startChallenge(env, email);
  // Both addresses already matched the exact public start schema in startChallenge.
  check(unknown.challenge_id !== known.challenge_id, 'closed registration reused a challenge ID');
  const invalid = { email, challenge_id: unknown.challenge_id, code: known.code };
  rejectedVerify(await verify(env, invalid), 400, 'unknown email cannot use a known code', 'invalid_code');
  expect(await operator.call('POST', ownerInvites, {}), 503, 'closed registration prevents operator issuance', 'registration_unavailable');
  await sleep(8500); // Core bounds asynchronous delivery attempts to eight seconds.
  check(!(await mailbox(env, 'closed-new')).length, 'unknown address received email with signup closed');
  await logout(env, operator);
}

export async function verifyExpiredInvite(env, operator, expired) {
  check(Date.now() > expired.expires, 'expiry probe requires a past issued deadline');
  const replacement = (await issueInvite(operator)).code;
  const payload = await requestCode(env, 'expired');
  rejectedVerify(await verify(env, payload, expired.code), 400, 'expired invite', 'invalid_invite');
  const account = verifiedAccount(env, await verify(env, payload, replacement), true, 30);
  await newWallet(account);
  await logout(env, account);
}

async function naturalExpiry(env) {
  const operator = await operatorLogin(env);
  try {
    const expired = await issueInvite(operator);
    console.log('INFO keeping the issued invite only in memory until the 24-hour deadline');
    while (Date.now() <= expired.expires) {
      await sleep(Math.min(60000, expired.expires - Date.now() + 1000));
      await env.assertLive();
    }
    await verifyExpiredInvite(env, operator, expired);
    console.log('PASS unused expired invitation rejected; same email challenge accepted a fresh invitation');
  } finally {
    await logout(env, operator);
  }
}

export async function existingKeepsInvite(env, operator, member) {
  const carry = (await issueInvite(operator)).code;
  const operatorAgain = await operatorLogin(env, carry);
  const memberAgain = await login(env, member.role, 30, carry);
  check(operatorAgain.session.tenant_id === operator.session.tenant_id &&
    memberAgain.session.tenant_id === member.session.tenant_id, 'invite changed existing identity');
  await newWallet(memberAgain);
  const payload = await requestCode(env, 'invite-proof');
  const redeemed = verifiedAccount(env, await verify(env, payload, carry), true, 30);
  await newWallet(redeemed);
  for (const account of [operatorAgain, memberAgain, redeemed]) await logout(env, account);
}

async function ordinary(env, operator) {
  const run = async (label, fn) => {
    try {
      const result = await fn();
      console.log('PASS ' + label);
      return result ?? true;
    } catch (error) {
      console.error(label);
      safeFailure(error);
      return null;
    }
  };
  const owner = await run('password paths disabled; missing and wrong invite retry; 20 concurrent email verifications yield one session cookie and credit',
    () => concurrentVerification(env, operator));
  await run('five wrong codes invalidate challenge', () => lockout(env));
  const foreign = await run('one invite races across two emails; loser retries with fresh invite and gets a separate account',
    () => inviteRace(env, operator));
  if (foreign) await run('ordinary account denied invite issuance', async () => {
    expect(await foreign.call('POST', ownerInvites, {}), 403, 'ordinary account invite issuance', 'wallet_owner_required');
  });
  if (owner) {
    if (foreign) {
      await run('separate account, model and device authorization', async () => {
        check(owner.session.tenant_id !== foreign.session.tenant_id, 'distinct emails map to same tenant');
        await deviceAndModels(env, owner, foreign);
      });
    }
    await run('restore, renew in place and reject foreign Origin', () => sessionCycle(env, owner));
    await run('recommendation from catalog with no runs or charges', () => recommendation(owner));
    await run('legacy chat writes rejected and current history requires a primary device', () => rejectLegacyChat(env, owner));
    const success = await run('all three platform CPU apps produce real outputs with zero charge (balance stays 30)', async () => {
      const copy = await template(owner, 'E2E 矿泉水瓶 ' + env.run);
      await cpuWorkflow(owner, {
        appId: 'csv-insights',
        name: 'E2E CSV 分析',
        config: { product: '合成订单合计', script: 'item,amount\na,10\nb,20\nc,30\n' },
        expectedSource: 'offline',
        expectedText: '合计 60；均值 20',
      });
      await cpuWorkflow(owner, {
        appId: 'knowledge-digest',
        name: 'E2E 知识检索',
        config: { product: 'warranty', script: '\n\nWarranty applies to the synthetic item.\n\nOther line.' },
        expectedSource: 'offline',
        expectedText: '[原文第 3 行] Warranty applies to the synthetic item.',
      });
      const wallet = await viewWallet(owner.call);
      walletPoints(wallet, 30);
      initialCredit(wallet);
      check(wallet.items.filter(item => item.type === 'charge').length === 0, 'free platform CPU apps must not charge wallet');
      return copy;
    });
    if (success) await run('read-only idempotency-key recovery returns the original run', () => readOnlyRecovery(owner, foreign, success));
    if (success && foreign) await run('cross-account history and wallet isolation', async () => {
      expect(await foreign.call('GET', success.path), 404, 'foreign run detail');
      check(!(await runPages(foreign.call)).some(run => run.id === success.detail.id), 'foreign run list leaks task');
      const wallet = await viewWallet(foreign.call);
      walletPoints(wallet, 30);
      initialCredit(wallet);
      check(wallet.items.length === 1, 'foreign wallet contains owner ledger entries');
    });
    await run('logout clears cookie and revokes old credential', () => logout(env, owner));
    if (success) await run('relogin restores history without rerun or extra credit', async () => {
      const again = await login(env, 'race', 30);
      check(again.session.tenant_id === owner.session.tenant_id, 'relogin changed account');
      const before = await viewWallet(again.call);
      const first = await runPages(again.call);
      const restored = expect(await again.call('GET', success.path), 200, 'history restored after reauthentication');
      check(restored.config?.product === success.detail.config.product && restored.config.script === success.detail.config.script &&
        JSON.stringify(restored.result) === JSON.stringify(success.detail.result), 'restored history lost original input/result');
      check(JSON.stringify(first) === JSON.stringify(await runPages(again.call)) &&
        JSON.stringify(before) === JSON.stringify(await viewWallet(again.call)), 'viewing history changed runs or ledger');
      initialCredit(before);
      const followUp = await template(again, 'E2E 翻页水杯 ' + env.run);
      const pages = await runPages(again.call, 1);
      check(pages.length === 4 && pages.some(item => item.id === followUp.detail.id) &&
        pages.some(item => item.id === success.detail.id), 'cursor walk omitted a run');
      await logout(env, again);
    });
  }
  if (foreign) {
    await run('existing operator and member do not consume supplied invite; new email can still redeem it',
      () => existingKeepsInvite(env, operator, foreign));
    await run('second account logout', () => logout(env, foreign));
  }
  console.log('NOT VERIFIED failed template hold release and database equal-timestamp ordering (needs isolated fault or data seeding)');
  console.log('NOT VERIFIED natural invite expiry in the ordinary run (dedicated invite-expiry mode)');
}

async function main() {
  const mode = process.argv[2] ?? 'ordinary';
  const closed = mode === 'registration-closed';
  check(process.argv.length <= 3 && ['ordinary', 'registration-closed', 'invite-expiry'].includes(mode), 'invalid API suite mode');
  const env = await environment();
  try {
    check(env.capabilities.public_registration_available !== closed, 'suite mode does not match the registration switch');
    try {
      await anonymousWindows(env);
      console.log('PASS anonymous Windows metadata, package, terms and consent denied');
    } catch (error) {
      safeFailure(error);
    }
    if (closed) {
      await closedRegistration(env);
      console.log('PASS registration closed: same public response, Mailpit delivery to known synthetic identity only');
    } else if (mode === 'invite-expiry') {
      await naturalExpiry(env);
    } else {
      expect(await env.call('POST', ownerInvites, { body: {} }), 401, 'anonymous invite issuance');
      const operator = await operatorLogin(env);
      try { await ordinary(env, operator); } finally { await logout(env, operator); }
    }
  } finally {
    await finishAudit(env);
  }
  console.log('NOT VERIFIED approved Windows package eligibility, real package bytes, authenticated terms and consent (no approved artifacts)');
  if (!closed) console.log('NOT VERIFIED Core restart, delivery fault modes and database-level account/session counts');
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  await main().catch(safeFailure);
}

