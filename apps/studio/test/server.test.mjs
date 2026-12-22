import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { createStudio } from '../server.mjs';

const secret = 'studio-test-secret';
const offer = { type: 'offer', sdp: 'v=0\r\nfake offer\r\n' };
const answer = { type: 'answer', sdp: 'v=0\r\nfake answer\r\n' };
const path = (id, action) => `/internal/runs/${id}/${action}`;
async function listener(t, server) {
  await new Promise((resolve, reject) => { server.once('error', reject); server.listen(0, '127.0.0.1', resolve); });
  t.after(() => new Promise((resolve) => { server.close(resolve); server.closeAllConnections(); }));
  return `http://127.0.0.1:${server.address().port}`;
}
function client(base) {
  return async (route, data, extra = {}) => {
    const { headers, ...opts } = extra;
    const response = await fetch(base + route, { method: data === undefined ? 'GET' : 'POST',
      headers: { 'x-runtime-secret': secret, ...(data === undefined ? {} : { 'content-type': 'application/json' }), ...headers },
      body: data === undefined ? undefined : JSON.stringify(data), ...opts });
    return { status: response.status, body: await response.json() };
  };
}
async function setup(t, handler, options = {}) {
  const root = await mkdtemp(join(process.env.STUDIO_TEST_TMP || tmpdir(), 'aether-studio-'));
  t.after(() => rm(root, { recursive: true, force: true }));
  const requests = [];
  const upstream = await listener(t, createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = JSON.parse(Buffer.concat(chunks).toString());
    requests.push([req.url, body]);
    const response = await (handler ? handler(req.url, body, requests.length) : req.url === '/offer' ? { ...answer, sessionid: `private-${requests.length}` } : { code: 0 });
    if (res.destroyed) return;
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify(response));
  }));
  const config = { liveTalkingURL: upstream, runtimeSecret: secret, statePath: join(root, 'runtime.json'), ...options };
  const studio = await listener(t, createStudio(config));
  return { studio, api: client(studio), requests, config };
}

test('public listener never exposes internal routes or service credentials', async (t) => {
  const publicURL = await listener(t, createStudio({ access: 'public', runtimeSecret: secret, liveTalkingURL: 'http://127.0.0.1:7999' }));
  const html = await fetch(publicURL);
  assert.equal(html.status, 200);
  assert.match(html.headers.get('content-security-policy'), /frame-ancestors http:\/\/localhost:3000$/);
  assert.equal(html.headers.get('access-control-allow-origin'), null);
  assert.match(await html.text(), /MOCK/);
  const config = await (await fetch(publicURL + '/studio-config.js')).text();
  assert.match(config, /localhost:3000/);
  assert.doesNotMatch(config, /studio-test-secret|7999/);
  assert.equal((await client(publicURL)('/internal/runtime')).status, 404);
  const privateURL = await listener(t, createStudio({ runtimeSecret: secret, access: 'private' }));
  assert.equal((await fetch(privateURL)).status, 404);
  assert.deepEqual(await client(privateURL)('/internal/runtime'), { status: 200, body: { live_available: false } });
});

test('credentials required and browser requests rejected even with the header', async (t) => {
  const { api, requests } = await setup(t);
  assert.deepEqual(await api('/internal/runtime'), { status: 200, body: { live_available: true } });
  const denied = await api(path('run-a', 'offer'), offer, { headers: { 'x-runtime-secret': 'bad' } });
  assert.equal(denied.status, 403);
  assert.equal((await api(path('run-a', 'offer'), offer, { headers: { origin: 'http://localhost:3000' } })).status, 403);
  assert.equal((await api(path('run-a', 'offer'), offer, { headers: { 'sec-fetch-site': 'same-origin' } })).status, 403);
  assert.equal((await api(path('run-a', 'offer'), undefined, { method: 'OPTIONS', headers: { origin: 'https://other.test', 'access-control-request-method': 'POST' } })).status, 403);
  assert.deepEqual(requests, []);
});

test('run IDs bind independent upstream sessions; no browser-provided routing parameters forwarded', async (t) => {
  const { api, requests } = await setup(t);
  const offered = await api(path('run-a', 'offer'), { ...offer, sessionid: 'spoofed', tts_server: 'https://invalid.test' });
  assert.deepEqual(offered, { status: 200, body: answer });
  assert.deepEqual(await api(path('run-b', 'offer'), offer), { status: 200, body: answer });
  assert.equal((await api(path('other', 'speak'), { text: 'denied', sessionid: 'private-1' })).status, 409);
  assert.equal((await api(path('run-a', 'offer'), offer)).status, 409);
  assert.equal((await api(path('run-b', 'speak'), { text: '欢迎来到直播间', sessionid: 'private-1' })).status, 200);
  assert.equal((await api(path('run-a', 'interrupt'), { sessionid: 'private-2' })).status, 200);
  assert.deepEqual(requests, [
    ['/offer', offer], ['/offer', offer],
    ['/human', { sessionid: 'private-2', type: 'echo', text: '欢迎来到直播间', interrupt: false }],
    ['/interrupt_talk', { sessionid: 'private-1' }],
  ]);
});

test('stop tombstones persist and distinguish no offer from unconfirmed remote release', async (t) => {
  const { api, config } = await setup(t);
  const noOffer = await api(path('no-offer', 'stop'), undefined, { method: 'POST' });
  assert.equal(noOffer.status, 200);
  assert.equal(noOffer.body.released, true);
  assert.ok(Number.isFinite(Date.parse(noOffer.body.released_at)));
  assert.equal((await api(path('with-offer', 'offer'), offer)).status, 200);
  assert.deepEqual(await api(path('with-offer', 'stop'), {}), { status: 200, body: { released: false } });
  const restarted = client(await listener(t, createStudio(config)));
  assert.equal((await restarted(path('no-offer', 'offer'), offer)).status, 409);
  assert.deepEqual(await restarted(path('no-offer', 'stop'), {}), noOffer);
  assert.equal((await restarted(path('with-offer', 'speak'), { text: 'blocked' })).status, 409);
  assert.deepEqual(await restarted(path('with-offer', 'stop'), {}), { status: 200, body: { released: false } });
});

test('engine session disappearance produces a durable release observation, not an interrupt acknowledgment', async (t) => {
  let released = false;
  const { api, config, requests } = await setup(t, async (route) => route === '/offer'
    ? { ...answer, sessionid: 'allocated-sid' }
    : released ? { code: -1, msg: 'session not found' } : { code: 0 });
  assert.equal((await api(path('gone', 'offer'), offer)).status, 200);
  assert.deepEqual(await api(path('gone', 'stop'), {}), { status: 200, body: { released: false } });
  released = true;
  const attested = await api(path('gone', 'stop'), {});
  assert.equal(attested.status, 200);
  assert.equal(attested.body.released, true);
  assert.ok(Number.isFinite(Date.parse(attested.body.released_at)));
  const restarted = client(await listener(t, createStudio(config)));
  assert.deepEqual(await restarted(path('gone', 'stop'), {}), attested);
  assert.equal(requests.length, 3);
});

test('stop races a pending offer, suppresses its answer and interrupts the bound ID', async (t) => {
  const { promise: offered, resolve: offerStarted } = Promise.withResolvers();
  const { promise: gated, resolve: continueOffer } = Promise.withResolvers();
  const { api, requests } = await setup(t, async (route) => {
    if (route !== '/offer') return { code: 0 };
    offerStarted();
    await gated;
    return { ...answer, sessionid: 'pending-sid' };
  });
  const starting = api(path('racing', 'offer'), offer);
  await offered;
  const stopping = api(path('racing', 'stop'), {});
  // During the gated offer a second offer cannot allocate. Its error shows when stop took effect.
  const deadline = Date.now() + 2000;
  let rejection;
  try {
    do { rejection = (await api(path('racing', 'offer'), offer)).body.error?.code; }
    while (Date.now() < deadline && rejection === 'media_busy');
  } finally { continueOffer(); }
  assert.equal(rejection, 'run_stopped');
  assert.equal((await starting).status, 409);
  assert.deepEqual(await stopping, { status: 200, body: { released: false } });
  assert.deepEqual(requests, [['/offer', offer], ['/interrupt_talk', { sessionid: 'pending-sid' }]]);
});

test('upstream failure, invalid payloads and timed-out allocations do not return fake success', async (t) => {
  const { api, requests } = await setup(t, async () => { await new Promise((done) => setTimeout(done, 300)); return { code: -1, msg: 'private info' }; }, { timeoutMs: 100 });
  assert.equal((await api(path('bad', 'offer'), { type: 'offer', sdp: 'bad' })).status, 400);
  assert.equal((await api(path('large', 'speak'), { text: 'a'.repeat(100000) })).status, 413);
  const result = await api(path('unknown', 'offer'), offer);
  assert.equal(result.status, 502);
  assert.doesNotMatch(JSON.stringify(result), /private info/);
  assert.equal((await api(path('unknown', 'offer'), offer)).status, 409);
  assert.deepEqual(await api(path('unknown', 'stop'), {}), { status: 200, body: { released: false } });
  assert.deepEqual(requests, [['/offer', offer]]);
});
