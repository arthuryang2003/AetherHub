import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createServer } from 'node:https';
import { createServer as createTCPServer } from 'node:net';
import { createInterface } from 'node:readline';
import { once } from 'node:events';
import { readFile, rm, stat, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { anonymousWindows, closedRegistration, concurrentVerification, existingKeepsInvite, inviteRace,
  operatorLogin, runPages, verifyExpiredInvite } from './api.mjs';
import { launch } from './chromium.mjs';
import { browserAccount } from './p34.mjs';
import { parseNodeTaskLog } from './path-b-browser.mjs';
import { fixtureDatabaseRole, fixturePackage, fixturePaths, fixtureTag, listeners as pathBListeners, validateProof } from './path-b-profile.mjs';
import { cookieName, eventually, gatewayOrigin, inspectSockets, instanceFile, loopbackOrigin, mailpitOrigin, modelFixtureOrigin, operatorAddress,
  outputDirectory, probeSMTP, root, sessionFields, token, transport, validateInstance } from './common.mjs';

test('sessionFields validates precision point_minor while staying compatible with integer-only payloads', () => {
  const base = {
    tenant_id: 'tenant_fixture', display_name: 'Fixture', balance_points: 29, available_points: 29,
    unit: 'points', demo: false, expires_at: new Date(Date.now() + 60000).toISOString(),
  };
  sessionFields(base, 29);
  sessionFields({ ...base, precision: { unit: 'point_minor', scale: 100, balance_minor: 2965, available_minor: 2965, held_minor: 0 } }, 29, 2965);
  assert.throws(() => sessionFields({ ...base, precision: { unit: 'point_minor', scale: 100, balance_minor: 2800, available_minor: 2800, held_minor: 0 } }, 29));
});

test('entry points deny debug logging before contacting any local instance', () => {
  const clean = Object.fromEntries(Object.entries(process.env).filter(([name]) =>
    !/^(AETHER_E2E_|SSLKEYLOGFILE$|NODE_DEBUG$|NODE_OPTIONS$)/i.test(name)));
  const approved = ['--instance', 'f'.repeat(32)];
  for (const [entry, command] of [['api.mjs', []], ['api.mjs', ['registration-closed']], ['api.mjs', ['invite-expiry']],
    ['browser.mjs', approved], ['browser.mjs', ['workflows', ...approved]], ['p34.mjs', ['protocol', ...approved]],
    ['p34.mjs', ['browser-switch', ...approved]],
    ['p34.mjs', ['windows-preflight', ...approved]],
    ['path-b-browser.mjs', [...approved, '--node-exe', 'dummy.exe']]]) {
    const blocked = spawnSync(process.execPath, [entry, ...command], {
      cwd: root, env: { ...clean, NODE_DEBUG: 'http' }, encoding: 'utf8', timeout: 5000, windowsHide: true,
    });
    assert.equal(blocked.status, 1);
    assert.match(blocked.stderr, /disable debug and key logging/);
  }
});

function instanceFixture(now) {
  return {
    instance: 'f'.repeat(32), origin: gatewayOrigin, mailpit: mailpitOrigin, expires_at: new Date(now + 25000).toISOString(),
    ca_file: join(dirname(instanceFile), 'local-dev', 'caddy-data', 'pki', 'authorities', 'local', 'root.crt'),
    database: { name: 'aetherhub_v2', host: '127.0.0.1', port: 56432, auth: 'scram-sha-256' },
    pids: { launcher: 100, postgres: 101, smtp: 102, mailpit: 102, caddy: 103, core: 104, agents: 105, web: 106 },
    isolation: { tcp_loopback_listeners_verified: true, public_registration_available: true, invite_required: true, windows_artifacts_configured: false },
    egress: { http_proxy: 'http://127.0.0.1:1', https_proxy: 'http://127.0.0.1:1', no_proxy: '127.0.0.1,127.0.0.2',
      proxy_port_unused: true, smtp: '127.0.0.1:56025', smtp_recipient_domain: 'example.test', smtp_relay_configured: false, ses_configured: false,
      model_service_transport_enabled: false, model_service_inference_enabled: false, provider_credentials_passed: false,
      os_firewall_enforced_by_launcher: false },
  };
}

test('launcher proof rejects stale leases, unexpected paths, services and settings', () => {
  const now = Date.now();
  const proof = instanceFixture(now);
  assert.equal(validateInstance(proof, { now, needWeb: true }), proof);
  for (const changed of [
    { instance: 'f'.repeat(31) }, { origin: 'https://outside.invalid:56443' },
    { origin: 'https://127.0.0.1:56443' }, { mailpit: 'http://127.0.0.1:58025' },
    { expires_at: new Date(now).toISOString() }, { expires_at: new Date(now + 31000).toISOString() },
    { ca_file: join(root, 'root.crt') }, { database: { ...proof.database, name: 'postgres' } },
    { pids: { ...proof.pids, smtp: 200 } }, { isolation: { ...proof.isolation, invite_required: false } },
    { egress: { ...proof.egress, smtp_recipient_domain: 'outside.invalid' } },
    { egress: { ...proof.egress, model_service_inference_enabled: true } },
  ]) assert.throws(() => validateInstance({ ...proof, ...changed }, { now, needWeb: true }));
  delete proof.pids.web;
  assert.equal(validateInstance(proof, { now }), proof);
  assert.throws(() => validateInstance(proof, { now, needWeb: true }), /service PID/);
});

function pathBProofFixture(marker, now) {
  const paths = fixturePaths(marker);
  const sha = 'a'.repeat(64);
  return {
    instance: marker,
    model_fixture: true,
    origin: modelFixtureOrigin,
    mailpit: 'http://' + pathBListeners.mailpit,
    ca_file: paths.caFile,
    ca_sha256: 'e'.repeat(64),
    core_sha256: sha,
    core_build: {
      exe: paths.executable,
      package: fixturePackage,
      tags: [fixtureTag],
      go_version: 'go version go1.24.11 windows/amd64',
      sha256: sha,
    },
    database: { name: 'aetherhub_v2', host: '127.0.0.1', port: 57632, auth: 'scram-sha-256', role: fixtureDatabaseRole },
    pids: { launcher: 100, caddy: 101, core: 102, web: 103, postgres: 104, mailpit: 105, smtp: 105 },
    expires_at: new Date(now + 25000).toISOString(),
    isolation: {
      tcp_loopback_listeners_verified: true,
      invite_required: true,
      public_registration_available: true,
      windows_artifacts_configured: false,
    },
    egress: {
      http_proxy: 'http://127.0.0.1:1',
      https_proxy: 'http://127.0.0.1:1',
      no_proxy: '127.0.0.1,127.0.0.3',
      proxy_port_unused: true,
      smtp: pathBListeners.smtp,
      smtp_recipient_domain: 'example.test',
      smtp_relay_configured: false,
      ses_configured: false,
      model_service_transport_enabled: false,
      model_service_inference_enabled: false,
      provider_credentials_passed: false,
      os_firewall_enforced_by_launcher: false,
      offline_model_adapter: true,
    },
  };
}

test('Path B validateProof enforces run-<instance>, core_build.exe, database.role and rejects arbitrary paths', () => {
  const now = Date.now();
  const marker = 'b'.repeat(32);
  const other = 'c'.repeat(32);
  const valid = pathBProofFixture(marker, now);
  assert.equal(validateProof(valid, marker, now), valid);
  for (const mutated of [
    { ca_file: join(dirname(valid.ca_file), '..', '..', '..', 'local-dev', 'caddy-data', 'pki', 'authorities', 'local', 'root.crt') },
    { ca_file: fixturePaths(other).caFile },
    { ca_file: join(root, 'root.crt') },
    { ca_sha256: undefined },
    { ca_sha256: 'not-a-sha256' },
    { core_build: { ...valid.core_build, exe: fixturePaths(other).executable } },
    { core_build: { ...valid.core_build, exe: join(root, 'local-model-fixture.exe') } },
    { core_build: { ...valid.core_build, sha256: 'd'.repeat(64) } },
    { core_build: { ...valid.core_build, package: './cmd/api' } },
    { core_build: { ...valid.core_build, tags: [] } },
    { database: { ...valid.database, role: 'postgres' } },
    { database: { ...valid.database, role: undefined } },
    { egress: { ...valid.egress, offline_model_adapter: false } },
    { egress: { ...valid.egress, model_service_inference_enabled: true } },
    { pids: { ...valid.pids, web: undefined } },
  ]) {
    assert.throws(() => validateProof({ ...valid, ...mutated }, marker, now));
  }
});

test('parseNodeTaskLog requires exact matching task ID for both CPU task claimed and CPU task receipt', () => {
  const taskId = 'nt_0123456789abcdef';
  assert.deepEqual(parseNodeTaskLog([
    '2026/12/27 CPU task claimed id=' + taskId + ' kind=cpu-summary-v1',
    '2026/12/27 CPU task receipt id=' + taskId + ' status=SUCCEEDED',
  ], taskId), { claimed: true, receipt: true });
  assert.deepEqual(parseNodeTaskLog([
    '2026/12/27 CPU task claimed id=nt_other kind=cpu-summary-v1',
    '2026/12/27 CPU task receipt id=' + taskId + ' status=SUCCEEDED',
  ], taskId), { claimed: false, receipt: true });
  assert.deepEqual(parseNodeTaskLog([], taskId), { claimed: false, receipt: false });
});

test('live socket table parser detects wrong listeners, PID drift and external TCP peers', () => {
  const proof = instanceFixture(Date.now());
  const sockets = [
    '127.0.0.1:56432 0.0.0.0:0 LISTENING 101', '127.0.0.1:56025 0.0.0.0:0 LISTENING 102',
    '127.0.0.1:56825 0.0.0.0:0 LISTENING 102', '127.0.0.2:56443 0.0.0.0:0 LISTENING 103',
    '127.0.0.1:56880 0.0.0.0:0 LISTENING 104', '127.0.0.1:56882 0.0.0.0:0 LISTENING 105',
    '127.0.0.1:56881 0.0.0.0:0 LISTENING 106', '127.0.0.1:57000 127.0.0.1:56432 ESTABLISHED 104',
  ].map(row => '  TCP  ' + row).join('\r\n');
  assert.deepEqual(inspectSockets(sockets, proof), { watched: 7, nonLoopback: 0 });
  assert.throws(() => inspectSockets(sockets.replace('127.0.0.2:56443', '0.0.0.0:56443'), proof), /caddy/);
  assert.throws(() => inspectSockets(sockets.replace('LISTENING 101', 'LISTENING 888'), proof), /postgres/);
  assert.throws(() => inspectSockets(sockets + '\r\nTCP [::]:56443 [::]:0 LISTENING 103', proof), /caddy/);
  assert.throws(() => inspectSockets(sockets + '\r\nTCP 0.0.0.0:1 0.0.0.0:0 LISTENING 888', proof), /deny-proxy/);
  assert.throws(() => inspectSockets(sockets.replace('127.0.0.1:56432 ESTABLISHED', '192.0.2.3:443 SYN_SENT'), proof), /non-loopback/);
  assert.throws(() => inspectSockets(sockets + '\r\nTCP [::1]:50000 [2001:db8::1]:443 ESTABLISHED 106', proof), /non-loopback/);
  assert.throws(() => inspectSockets('', proof), /unavailable/);
});

test('loopback SMTP probe checks real recipient replies and never sends DATA', async () => {
  let forbidOutside = true;
  let dataCommands = 0;
  const server = createTCPServer(socket => {
    socket.write('220 local fixture\r\n');
    createInterface({ input: socket }).on('line', line => {
      if (line === 'QUIT') return socket.end('221 closing\r\n');
      if (line === 'DATA') dataCommands++;
      if (line.startsWith('EHLO ')) return socket.write('250-local fixture\r\n250 SMTPUTF8\r\n');
      const denied = line.startsWith('RCPT TO:') && line.endsWith('@outside.invalid>') && forbidOutside;
      socket.write(denied ? '550 outside allowed test domain\r\n' : '250 accepted\r\n');
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();
  try {
    assert.equal(await probeSMTP('127.0.0.1', port), 550);
    forbidOutside = false;
    await assert.rejects(probeSMTP('127.0.0.1', port), /did not reject/);
    assert.equal(dataCommands, 0);
  } finally {
    await new Promise(resolve => server.close(resolve));
  }
  await assert.rejects(probeSMTP('127.0.0.1', port), /Mailpit SMTP/);
});

function authFixture({ open = true, allowRepeat = false, consumeExisting = false } = {}) {
  const challenges = new Map(), roster = new Map([[operatorAddress, { tenant: 'fixture-operator', points: 0 }]]);
  const invites = new Map(), mail = [], sessions = new Map();
  const headers = { 'cache-control': 'no-store' };
  const res = (status, json, extra) => ({ status, json, headers: { ...headers, ...extra } });
  const err = (status, code, extra) => res(status, { error: { code } }, extra);
  const invite = expires => {
    const code = 'inv_' + token() + token().slice(0, 16);
    invites.set(code, expires);
    return { code, expires };
  };
  const env = {
    marker: token(), run: token(), capabilities: { public_registration_available: open },
    async mail(_method, path) {
      if (path.startsWith('/api/v1/messages')) return res(200, { messages: mail.map(({ ID, To }) => ({ ID, To })) });
      return res(200, mail.find(({ ID }) => path === '/api/v1/message/' + ID));
    },
    async call(method, path, request = {}) {
      const { body, headers: sent } = request;
      const cookie = sent?.Cookie;
      const actor = sessions.get(cookie);
      if (path === '/api/register' || (path === '/api/session' && method === 'POST')) return err(404, 'not_found');
      if (path === '/api/session' && method === 'DELETE') {
        sessions.delete(cookie);
        return res(204, undefined, { 'set-cookie': [cookieName + '=; Max-Age=0'] });
      }
      if (path === '/api/session' && !actor) return err(401, 'unauthenticated');
      if (path === '/api/owner/invites') {
        if (actor !== operatorAddress) return err(403, 'wallet_owner_required');
        if (!open) return err(503, 'registration_unavailable');
        const issued = invite(Date.now() + 86400000);
        return res(201, { code: issued.code, expires_at: new Date(issued.expires).toISOString() });
      }
      if (path === '/api/wallet') {
        const points = roster.get(actor).points;
        return res(200, { unit: 'points', balance_points: points, available_points: points, held_points: 0,
          items: [{ type: 'credit', amount_points: points }] });
      }
      if (path === '/api/auth/email/start') {
        const previous = challenges.get(body.email);
        if (previous && !previous.used) return err(429, 'email_rate_limited', { 'retry-after': '60' });
        const id = 'ech_' + token() + token().slice(0, 16);
        const deliver = open || roster.has(body.email);
        challenges.set(body.email, { id, used: false, deliver });
        if (deliver) mail.push({ ID: token(), To: [{ Address: body.email }], Text: 'Your sign-in code is 123456.' });
        return res(202, { challenge_id: id, expires_in: 600, resend_after: 60, delivery: 'accepted' });
      }
      if (path === '/api/auth/email/verify') {
        const challenge = challenges.get(body.email);
        if (!challenge?.deliver || body.challenge_id !== challenge.id || body.code !== '123456') return err(400, 'invalid_code');
        if (challenge.used) return err(409, 'challenge_used');
        const first = !roster.has(body.email);
        if (first) {
          if (!body.invite_code) return err(400, 'invite_required');
          if (!(invites.get(body.invite_code) > Date.now())) return err(400, 'invalid_invite');
          if (!allowRepeat) invites.delete(body.invite_code);
          roster.set(body.email, { tenant: token(), points: 30 });
        } else if (consumeExisting && body.invite_code) invites.delete(body.invite_code);
        challenge.used = true;
        const { tenant, points } = roster.get(body.email);
        const newCookie = cookieName + '=' + token();
        sessions.set(newCookie, body.email);
        return res(200, { tenant_id: tenant, display_name: 'Fixture', balance_points: points, available_points: points,
          demo: false, unit: 'points', expires_at: new Date(Date.now() + 86400000).toISOString(), new_account: first },
        { 'set-cookie': [newCookie + '; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=3600'] });
      }
      if (path === '/api/node/downloads') return res(200, { downloads: [], internal_test_only: true });
      return err(401, 'unauthenticated');
    },
  };
  return { env, invite };
}

test('invite assertions exercise operator Mailpit sign-in, missing/unknown and used invites, and both races', async () => {
  const { env } = authFixture();
  const operator = await operatorLogin(env);
  await concurrentVerification(env, operator);
  const member = await inviteRace(env, operator);
  await existingKeepsInvite(env, operator, member);
  const broken = authFixture({ allowRepeat: true });
  await assert.rejects(inviteRace(broken.env, await operatorLogin(broken.env)), /observed 2/);
  const consuming = authFixture({ consumeExisting: true });
  const issuer = await operatorLogin(consuming.env);
  const existing = await inviteRace(consuming.env, issuer);
  await assert.rejects(existingKeepsInvite(consuming.env, issuer, existing), /verify email HTTP 400 expected 200/);
});

test('expired invite denial keeps the email challenge usable with a fresh operator invite', async () => {
  const { env, invite } = authFixture();
  const operator = await operatorLogin(env);
  await verifyExpiredInvite(env, operator, invite(Date.now() - 1000));
  await assert.rejects(verifyExpiredInvite(env, operator, invite(Date.now() + 1000)), /past issued deadline/);
});

test('closed registration only delivers to operator; anonymous Windows responses contain no release', async () => {
  const { env } = authFixture({ open: false });
  await closedRegistration(env);
  await anonymousWindows(env);
  const http = env.call;
  env.call = (method, path, request) => path === '/api/node/downloads'
    ? http(method, path, request).then(response => ({ ...response, json: { ...response.json, version: '2.0.0-dev' } }))
    : http(method, path, request);
  await assert.rejects(anonymousWindows(env), /release metadata/);
});

test('transport accepts the fixed HTTPS IP and rejects noncanonical or redirected paths', () => {
  assert.equal(loopbackOrigin(gatewayOrigin, 'https'), gatewayOrigin);
  for (const invalid of [
    'https://localhost:56443', 'https://127.1:56443', 'https://127.0.0.2:443',
    'https://127.0.0.2:65536', 'https://127.0.0.2:56443/', 'https://127.0.0.2:56443@example.test',
    'https://127.0.0.2:56443?x=1',
  ]) assert.throws(() => loopbackOrigin(invalid, 'https'));
  const call = transport(gatewayOrigin, Buffer.from('not used'));
  for (const path of ['//example.test/', '/\\example.test/', 'https://example.test/', '/with#fragment']) {
    assert.throws(() => call('GET', path), /unsafe request path/);
  }
});

const row = (id, updated_at) => ({ id, updated_at, app_id: 'copywriter', status: 'SUCCEEDED', budget_points: 0, spent_points: 0 });
const tick = '2026-12-26T12:00:00.123456700Z';
function fakeWalk(pages) {
  let cursor;
  return async (method, url) => {
    assert.equal(method, 'GET');
    assert.equal(url, '/api/runs?limit=1' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : ''));
    const json = pages.shift();
    assert.ok(json, 'walker read past the final page');
    cursor = json.next_cursor;
    return { status: 200, json };
  };
}

test('run history walker requires a strict terminal page and stable cross-page tie order', async () => {
  const pages = [
    { items: [row('run_z', '2026-12-26T12:00:00.123456701Z')], next_cursor: 'cursor1+=' },
    { items: [row('run_a', tick)], next_cursor: 'cursor2' },
    { items: [row('run_b', tick)], next_cursor: null },
  ];
  assert.deepEqual((await runPages(fakeWalk(pages), 1)).map(r => r.id), ['run_z', 'run_a', 'run_b']);
  assert.deepEqual(await runPages(fakeWalk([{ items: [], next_cursor: null }]), 1), []);
  await assert.rejects(runPages(fakeWalk([{ items: [] }]), 1), /page shape/);
  for (const cursor of ['', ' ', false, 0, [], {}]) {
    await assert.rejects(runPages(fakeWalk([{ items: [], next_cursor: cursor }]), 1), /page shape/);
  }
  await assert.rejects(runPages(fakeWalk([{ items: [row('run_a', tick), row('run_b', tick)], next_cursor: null }]), 1), /ignored limit/);
  await assert.rejects(runPages(fakeWalk([{ items: [], next_cursor: 'cursor1' }]), 1), /nonadvancing/);
  await assert.rejects(runPages(fakeWalk([
    { items: [row('run_a', tick)], next_cursor: 'cursor1' },
    { items: [row('run_b', tick)], next_cursor: 'cursor1' },
  ]), 1), /nonadvancing/);
  await assert.rejects(runPages(fakeWalk([
    { items: [row('run_b', tick)], next_cursor: 'cursor1' },
    { items: [row('run_a', tick)], next_cursor: null },
  ]), 1), /updated_at desc then id asc/);
  await assert.rejects(runPages(fakeWalk([
    { items: [row('run_a', tick)], next_cursor: 'cursor1' },
    { items: [row('run_a', tick)], next_cursor: null },
  ]), 1), /duplicate id/);
});

test('actual Chromium on an ephemeral 127.0.0.2 TLS fixture exercises receipt loss and egress controls',
  { timeout: 60000 }, async () => {
    const dir = await outputDirectory('selftest-');
    let server, browser;
    try {
      await writeFile(join(dir, 'openssl.cnf'), '[req]\nprompt=no\ndistinguished_name=dn\nx509_extensions=tls\n' +
        '[dn]\nCN=127.0.0.2\n[tls]\nsubjectAltName=IP:127.0.0.2\n');
      const certificate = spawnSync('openssl', [
        'req', '-config', 'openssl.cnf', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', 'key.pem',
        '-out', 'cert.pem', '-days', '1',
      ], { cwd: dir, stdio: 'ignore', timeout: 10000, windowsHide: true,
        env: { ...process.env, TMP: dir, TEMP: dir, TMPDIR: dir, RANDFILE: join(dir, '.rnd') } });
      assert.equal(certificate.status, 0, 'local OpenSSL certificate generation');
      const ca = await readFile(join(dir, 'cert.pem'));
      const key = await readFile(join(dir, 'key.pem'));
      let submitted = 0;
      const isolatedContextHits = [0, 0];
      server = createServer({ cert: ca, key }, (request, response) => {
        if (request.url === '/favicon.ico') return response.writeHead(204).end();
        if (request.url === '/api/capabilities') return response.writeHead(200, { 'Content-Type': 'application/json' }).end('{}');
        if (request.url === '/api/session') {
          const cookie = request.headers.cookie;
          const slot = [cookieName + '=fixture-browser-a', cookieName + '=fixture-browser-b'].indexOf(cookie);
          const matches = slot !== -1;
          if (matches) isolatedContextHits[slot]++;
          return response.writeHead(matches ? 200 : 401, { 'Content-Type': 'application/json' })
            .end(JSON.stringify(matches ? { tenant_id: 'fixture-tenant' } : {}));
        }
        if (request.method === 'POST' && request.url === '/api/auth/email/start') {
          return response.writeHead(429, { 'Retry-After': '12' }).end();
        }
        if (request.method === 'POST' && request.url === '/api/runs') {
          submitted++;
          return response.writeHead(201, { 'Content-Type': 'application/json' }).end('{"id":"run_fixture"}');
        }
        if (request.url === '/api/runs/by-idempotency-key') {
          return response.writeHead(request.headers['idempotency-key'] === 'local-fixture-key' ? 200 : 404).end();
        }
        if (request.url === '/redirect') return response.writeHead(302, { Location: '//blocked.invalid/' }).end();
        response.writeHead(200, {
          'Content-Type': 'text/html; charset=utf-8',
          'Set-Cookie': cookieName + '=fixture; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=120',
        }).end('<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">' +
          '<input aria-label="test paste" onpaste="event.preventDefault(); this.value = event.clipboardData.getData(\'text\')">');
      });
      server.listen(0, '127.0.0.1');
      await once(server, 'listening');
      const wrongHost = 'https://127.0.0.1:' + server.address().port;
      await assert.rejects(launch({ origin: wrongHost, ca }), /requires a trusted isolated certificate/);
      await new Promise(resolve => server.close(resolve));
      server.listen(0, '127.0.0.2');
      await once(server, 'listening');
      const origin = 'https://127.0.0.2:' + server.address().port;
      assert.equal((await transport(origin, ca)('GET', '/redirect')).status, 302);
      let live = true;
      browser = await launch({ origin, ca, assertLive: async () => {
        if (!live) throw new Error('synthetic proof ceased to be valid');
      } });
      const identity = { tenant_id: 'fixture-tenant' };
      const first = await browserAccount(browser, { origin }, { cookie: cookieName + '=fixture-browser-a', session: identity });
      const second = await browserAccount(browser, { origin }, { cookie: cookieName + '=fixture-browser-b', session: identity });
      assert.equal((await first.call('GET', '/api/session')).status, 200);
      assert.equal((await second.call('GET', '/api/session')).status, 200);
      assert.deepEqual(isolatedContextHits, [2, 2]);
      await first.dispose();
      await second.dispose();
      const context = await browser.context();
      const page = await context.page();
      await page.front();
      await page.size(390, 844);
      await page.goto('/');
      assert.equal(await page.evaluate('innerWidth'), 390);
      await page.click('input');
      await page.paste('123 456');
      assert.equal(await page.evaluate('document.querySelector("input").value'), '123 456');
      assert.equal(await page.evaluate('document.cookie'), '');
      assert.equal((await page.sessionCookies()).find(cookie => cookie.name === cookieName)?.httpOnly, true);
      assert.equal(await page.evaluate('fetch("/api/auth/email/start",{method:"POST"}).then(response => response.status)'), 429);
      assert.deepEqual(page.events.find(event => event.pathname === '/api/auth/email/start' && event.status),
        { pathname: '/api/auth/email/start', status: 429, retryAfter: 12 });
      const other = await context.page();
      await other.front();
      await eventually(() => page.evaluate('document.visibilityState === "hidden"'), 'real background tab', 3500);
      await page.front();
      await eventually(() => page.evaluate('document.visibilityState === "visible"'), 'real foreground tab', 3500);
      await other.close();
      const shot = join(dir, 'fixture.png');
      await page.screenshot(shot);
      assert.ok((await stat(shot)).size > 50, 'fixture screenshot generated');
      page.dropRunReceipt();
      assert.equal(await page.evaluate('fetch("/api/runs",{method:"POST",headers:{"Idempotency-Key":"local-fixture-key"}})' +
        '.then(() => false, () => true)'), true);
      assert.equal(await page.evaluate('fetch("/api/runs/by-idempotency-key",{headers:{"Idempotency-Key":"local-fixture-key"}})' +
        '.then(response => response.status)'), 200);
      assert.equal(submitted, 1);
      assert.deepEqual(page.receiptLoss(), { submissions: 1, dropped: 1, matched: 1 });
      assert.deepEqual(browser.traffic(), { forbidden: 0, deniedProxy: 0 });
      assert.equal(await page.evaluate('fetch("https://blocked.invalid/",{mode:"no-cors"}).then(() => false, () => true)'), true);
      assert.equal(browser.traffic().forbidden, 1);
      live = false;
      const before = submitted;
      assert.equal(await page.evaluate('fetch("/api/runs",{method:"POST"}).then(() => false, () => true)'), true);
      assert.equal(submitted, before);
      assert.equal(browser.traffic().forbidden, 2);
      await context.dispose();
    } finally {
      try { if (browser) await browser.close(); }
      finally {
        if (server?.listening) await new Promise(resolve => server.close(resolve));
        await rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
      }
    }
  });
