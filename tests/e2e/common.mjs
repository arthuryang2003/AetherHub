import { readFile, realpath, mkdir, lstat, mkdtemp } from 'node:fs/promises';
import { execFile } from 'node:child_process';
import { createHash, randomBytes, X509Certificate } from 'node:crypto';
import { request as http } from 'node:http';
import { request as https } from 'node:https';
import { createConnection } from 'node:net';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { dirname, isAbsolute, join, resolve } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

export { sleep };
export const root = dirname(fileURLToPath(import.meta.url));
export const local = join(root, '.local');
export const token = () => randomBytes(16).toString('hex');
export const cookieName = '__Host-aetherhub_session';
export const primaryHeader = 'X-Chat-Primary-Device';
export const gatewayOrigin = 'https://127.0.0.2:56443';
export const modelFixtureOrigin = 'https://127.0.0.3:57643';
export const mailpitOrigin = 'http://127.0.0.1:56825';
export const instanceFile = resolve(root, '../../deploy/.aether/v2-parallel-native/e2e-instance.json');
export const operatorAddress = 'operator@example.test';
const runtime = join(dirname(instanceFile), 'local-dev');
const publicCA = join(runtime, 'caddy-data', 'pki', 'authorities', 'local', 'root.crt');
const listeners = {
  caddy: '127.0.0.2:56443', core: '127.0.0.1:56880', postgres: '127.0.0.1:56432',
  agents: '127.0.0.1:56882', mailpit: '127.0.0.1:56825', smtp: '127.0.0.1:56025', web: '127.0.0.1:56881',
};

export function managedProfile(name) {
  if (name === undefined) return { instanceFile, runtime, publicCA, listeners, gatewayOrigin, mailpitOrigin };
  check(typeof name === 'string' && /^\.next-p3-real-[a-zA-Z0-9]{6}$/.test(name), 'invalid managed Web runtime name');
  // Mirror v2-real-profile.py, using a basename only. No arbitrary proof paths or URLs.
  const profile = resolve(root, '../../apps/web', name, 'profile');
  const run = join(profile, 'local-dev');
  return {
    instanceFile: join(profile, 'e2e-instance.json'), runtime: run,
    publicCA: join(run, 'caddy-data', 'pki', 'authorities', 'local', 'root.crt'),
    gatewayOrigin: 'https://127.0.0.2:57043', mailpitOrigin: 'http://127.0.0.1:57026',
    listeners: {
      caddy: '127.0.0.2:57043', core: '127.0.0.1:57080', postgres: '127.0.0.1:57032',
      agents: '127.0.0.1:57082', mailpit: '127.0.0.1:57026', smtp: '127.0.0.1:57025', web: '127.0.0.1:57081',
    },
  };
}

export function approvedMarker(value) {
  check(typeof value === 'string' && /^[a-f0-9]{32}$/.test(value), 'explicit approved instance marker required');
  return value;
}

export class CheckError extends Error {}
export function check(test, label) {
  if (!test) throw new CheckError(label);
}

export async function outputDirectory(prefix) {
  await mkdir(local, { recursive: true });
  const info = await lstat(local);
  check(info.isDirectory() && !info.isSymbolicLink() &&
    resolve(await realpath(local)) === join(await realpath(root), '.local'), 'unsafe output directory');
  return mkdtemp(join(local, prefix));
}

export function loopbackOrigin(value, scheme) {
  check(['https', 'http'].includes(scheme) && typeof value === 'string' &&
    new RegExp('^' + scheme + '://127\\.0\\.0\\.[12]:[1-9][0-9]{0,4}$').test(value), 'explicit IPv4 loopback origin required');
  let url;
  try { url = new URL(value); } catch { throw new CheckError('invalid loopback port'); }
  check(url.origin === value && url.port, 'nondefault loopback port required');
  return url.origin;
}

export function transport(base, ca, timeout = 15000, { modelFixture = false } = {}) {
  const scheme = base?.startsWith('https:') ? 'https' : 'http';
  if (modelFixture) check(base === modelFixtureOrigin, 'unexpected model fixture gateway');
  const origin = modelFixture ? modelFixtureOrigin : loopbackOrigin(base, scheme);
  if (scheme === 'https') check(ca?.length > 0, 'local HTTPS CA required');
  return (method, path, { body, headers = {} } = {}) => {
    check(/^\/(?!\/)[^\s\\#]*$/.test(path), 'unsafe request path');
    const target = new URL(path, origin);
    check(target.origin === origin, 'request left loopback origin');
    const data = body === undefined ? undefined : JSON.stringify(body);
    const options = {
      method, agent: false, timeout,
      headers: { accept: 'application/json', ...headers },
      ...(scheme === 'https' ? { ca, rejectUnauthorized: true } : {}),
    };
    if (data !== undefined) Object.assign(options.headers, {
      'content-type': 'application/json', 'content-length': Buffer.byteLength(data),
    });
    return new Promise((accept, reject) => {
      const fail = () => reject(new CheckError('local HTTP transport failed'));
      const req = (scheme === 'https' ? https : http)(target, options, res => {
        const parts = [];
        let size = 0;
        res.on('data', part => {
          size += part.length;
          if (size > 4 * 1024 * 1024) { fail(); res.destroy(); return; }
          parts.push(part);
        });
        res.on('error', fail);
        res.on('end', () => {
          let json;
          if (size && /^application\/json\b/i.test(res.headers['content-type'] ?? '')) {
            try { json = JSON.parse(Buffer.concat(parts).toString('utf8')); }
            catch { return reject(new CheckError('invalid JSON from local endpoint')); }
          }
          accept({ status: res.statusCode, headers: res.headers, json });
        });
      });
      req.on('error', fail);
      req.on('timeout', () => req.destroy());
      req.end(data);
    });
  };
}

export function expect(response, status, label, code) {
  check(response.status === status, label + ' HTTP ' + response.status + ' expected ' + status);
  if (code) check(response.json?.error?.code === code, label + ' expected error code ' + code);
  return response.json;
}

export async function eventually(probe, label, timeout = 15000) {
  const deadline = Date.now() + timeout;
  do {
    const value = await probe();
    if (value) return value;
    await sleep(200);
  } while (Date.now() < deadline);
  throw new CheckError(label + ' timed out');
}

const pid = value => Number.isSafeInteger(value) && value > 0 && value <= 0xffffffff;
const samePath = (a, b) => process.platform === 'win32' ? a.toLowerCase() === b.toLowerCase() : a === b;

export function validateInstance(proof, { needWeb = false, now = Date.now(), webProfile, marker } = {}) {
  const profile = managedProfile(webProfile);
  check(/^[a-f0-9]{32}$/.test(proof?.instance ?? ''), 'invalid isolated instance marker');
  if (marker !== undefined || webProfile !== undefined)
    check(proof.instance === approvedMarker(marker), 'instance marker does not match the approved instance');
  const expires = Date.parse(proof.expires_at);
  check(expires > now && expires - now <= 30000, 'stale or unfresh instance proof');
  check(proof.origin === profile.gatewayOrigin && proof.mailpit === profile.mailpitOrigin, 'unapproved gateway or Mailpit origin');
  check(typeof proof.ca_file === 'string' && isAbsolute(proof.ca_file) && samePath(resolve(proof.ca_file), profile.publicCA),
    'unexpected isolated CA file');
  const db = proof.database;
  check(db?.name === 'aetherhub_v2' && db.host === '127.0.0.1' && `${db.host}:${db.port}` === profile.listeners.postgres &&
    Number.isInteger(db.port) && db.auth === 'scram-sha-256',
    'unexpected isolated PostgreSQL identity');
  const pids = proof.pids;
  const distinct = ['launcher', 'caddy', 'core', 'postgres', 'agents', 'mailpit'];
  if (needWeb || pids?.web !== undefined) distinct.push('web');
  check(distinct.every(name => pid(pids?.[name])) && pids.smtp === pids.mailpit &&
    Object.keys(pids).length === distinct.length + 1 &&
    new Set(distinct.map(name => pids[name])).size === distinct.length, 'missing or invalid isolated service PID');
  const settings = proof.isolation;
  check(settings?.tcp_loopback_listeners_verified === true && settings.invite_required === true &&
    typeof settings.public_registration_available === 'boolean' && settings.windows_artifacts_configured === false,
    'unexpected invite-only or no-artifact isolation configuration');
  const egress = proof.egress;
  check(egress?.http_proxy === 'http://127.0.0.1:1' && egress.https_proxy === egress.http_proxy &&
    egress.no_proxy === '127.0.0.1,127.0.0.2' && egress.proxy_port_unused === true && egress.smtp === profile.listeners.smtp &&
    egress.smtp_recipient_domain === 'example.test' &&
    ['smtp_relay_configured', 'ses_configured', 'model_service_transport_enabled',
      'model_service_inference_enabled', 'provider_credentials_passed'].every(key => egress[key] === false),
    'missing or unsafe launcher egress settings');
  return proof;
}

async function readInstance(options) {
  const { instanceFile } = managedProfile(options.webProfile);
  const transient = err => ['EPERM', 'EBUSY', 'EACCES'].includes(err?.code);
  let lastError;
  for (let attempt = 0; attempt < 8; attempt++) {
    try {
      const info = await lstat(instanceFile);
      check(info?.isFile() && !info.isSymbolicLink() && info.size <= 16384, 'fresh deploy e2e-instance.json required');
      check(samePath(await realpath(instanceFile), instanceFile), 'isolated instance file leaves its expected path');
      const raw = await readFile(instanceFile, 'utf8');
      let proof;
      try { proof = JSON.parse(raw); }
      catch { throw new CheckError('unreadable isolated instance file'); }
      return validateInstance(proof, options);
    } catch (err) {
      lastError = err;
      if (!transient(err) || attempt === 7) break;
      await sleep(35 * (attempt + 1));
    }
  }
  if (lastError instanceof CheckError) throw lastError;
  throw new CheckError('fresh deploy e2e-instance.json required');
}

export function inspectSockets(output, proof, webProfile) {
  const { listeners } = managedProfile(webProfile);
  return inspectListenerSockets(output, proof, listeners);
}

export function inspectListenerSockets(output, proof, listeners) {
  const rows = [...output.matchAll(/^\s*TCP\s+(\S+):(\d+)\s+(\S+):(\d+)\s+(\S+)\s+(\d+)\s*$/gm)]
    .map(([, host, port, peer, peerPort, state, owner]) => ({ host, port, peer, peerPort, state, owner: Number(owner) }));
  check(rows.length > 0, 'Windows TCP socket table unavailable');
  for (const [name, address] of Object.entries(listeners)) {
    const port = address.split(':')[1];
    const bound = rows.filter(row => row.port === port && row.state === 'LISTENING');
    check(!proof.pids[name] && name === 'web' ? bound.length === 0 :
      bound.length === 1 && bound[0].host + ':' + port === address && bound[0].owner === proof.pids[name],
      'isolated listener address or PID mismatch for ' + name);
  }
  check(!rows.some(row => row.port === '1' && row.state === 'LISTENING'), 'local deny-proxy port is listening');
  const watched = new Set(Object.values(proof.pids));
  const nonLoopback = rows.filter(row => watched.has(row.owner) && row.peerPort !== '0' &&
    !/^(?:127\.\d+\.\d+\.\d+|\[(?:::ffff:127\.\d+\.\d+\.\d+|::1)\])$/i.test(row.peer)).length;
  check(nonLoopback === 0, 'TCP snapshot includes a non-loopback peer for an isolated process');
  return { watched: watched.size, nonLoopback };
}

export function socketTable() {
  check(process.platform === 'win32' && isAbsolute(process.env.SystemRoot ?? ''), 'Windows socket inspection is required');
  return new Promise((accept, reject) => {
    execFile(join(process.env.SystemRoot, 'System32', 'netstat.exe'), ['-ano'], {
      cwd: root, windowsHide: true, timeout: 5000, maxBuffer: 2 * 1024 * 1024,
    }, (error, stdout) => error ? reject(new CheckError('Windows TCP socket inspection failed')) : accept(stdout));
  });
}

export async function probeSMTP(host, port) {
  check(host === '127.0.0.1' && Number.isInteger(port), 'SMTP probe requires IPv4 loopback');
  const socket = createConnection({ host, port, timeout: 5000 });
  socket.on('timeout', () => socket.destroy());
  const lines = createInterface({ input: socket });
  socket.on('close', () => lines.close());
  const replies = lines[Symbol.asyncIterator]();
  async function reply(command) {
    if (command) socket.write(command + '\r\n');
    for (let line = 0; line < 25; line++) {
      const { value, done } = await replies.next();
      check(!done && /^\d{3}[ -]/.test(value), 'invalid Mailpit SMTP response');
      if (value[3] === ' ') return Number(value.slice(0, 3));
    }
    throw new CheckError('unbounded Mailpit SMTP response');
  }
  try {
    check(await reply() === 220 && await reply('EHLO example.test') === 250 &&
      await reply('MAIL FROM:<e2e-probe@example.test>') === 250, 'Mailpit SMTP probe handshake failed');
    const denied = await reply('RCPT TO:<e2e-probe@outside.invalid>');
    check(denied >= 500 && denied <= 599, 'Mailpit SMTP did not reject an out-of-domain recipient');
    check(await reply('RSET') === 250 && await reply('MAIL FROM:<e2e-probe@example.test>') === 250 &&
      await reply('RCPT TO:<e2e-probe@example.test>') === 250, 'Mailpit SMTP rejected the synthetic recipient domain');
    check(await reply('QUIT') === 221, 'Mailpit SMTP probe did not quit cleanly');
    return denied;
  } catch (error) {
    throw error instanceof CheckError ? error : new CheckError('Mailpit SMTP probe connection failed');
  } finally {
    lines.close();
    socket.destroy();
  }
}

export async function environment(options = {}) {
  check(!process.env.NODE_TLS_REJECT_UNAUTHORIZED, 'managed test requires default TLS verification');
  check(!process.env.SSLKEYLOGFILE && !process.env.NODE_DEBUG &&
    !/--(?:tls-keylog|inspect|trace|require|import)/.test(process.env.NODE_OPTIONS ?? ''), 'disable debug and key logging');
  const selected = managedProfile(options.webProfile);
  const { runtime, publicCA } = selected;
  const proof = await readInstance(options);
  const { instance: marker, origin } = proof;
  async function loadCA() {
    check(samePath(await realpath(publicCA).catch(() => ''), publicCA), 'isolated CA missing or redirected');
    const ca = await readFile(publicCA).catch(() => null);
    let cert;
    try { cert = new X509Certificate(ca); } catch { throw new CheckError('invalid isolated CA'); }
    check(cert.ca && Date.parse(cert.validFrom) <= Date.now() && Date.parse(cert.validTo) > Date.now(),
      'invalid or expired isolated CA');
    return ca;
  }
  const ca = await loadCA();
  const caDigest = createHash('sha256').update(ca).digest('hex');
  const profile = ({ instance, pids, isolation, egress }) => JSON.stringify([instance,
    Object.entries(pids).filter(([name]) => name !== 'web' || options.needWeb).sort(), isolation, egress]);
  const assertLive = async () => {
    const current = await readInstance(options);
    check(profile(current) === profile(proof), 'isolated instance changed during test');
    try { process.kill(current.pids.launcher, 0); }
    catch { throw new CheckError('isolated launcher is no longer running'); }
    return current;
  };
  const audit = async () => {
    const current = await assertLive();
    const pgData = join(runtime, 'pgdata');
    const pidFile = join(pgData, 'postmaster.pid');
    check(samePath(await realpath(pidFile).catch(() => ''), pidFile), 'isolated PostgreSQL PID file missing or redirected');
    const pg = await readFile(pidFile, 'utf8').catch(() => '');
    const [pgPid, reportedData, , pgPort] = pg.split(/\r?\n/);
    check(pgPid === String(current.pids.postgres) && pgPort === String(current.database.port) &&
      isAbsolute(reportedData) && samePath(await realpath(reportedData).catch(() => ''), pgData),
      'isolated PostgreSQL PID file does not match listener proof');
    check(createHash('sha256').update(await loadCA()).digest('hex') === caDigest, 'isolated CA changed during test');
    return inspectSockets(await socketTable(), current, options.webProfile);
  };
  const before = await audit();
  const smtpRejection = await probeSMTP('127.0.0.1', Number(selected.listeners.smtp.split(':')[1]));
  console.log('PASS isolated listener and PID checks, including PostgreSQL; Mailpit refused non-test RCPT (SMTP ' + smtpRejection + ')');
  console.log('PASS start TCP snapshot: ' + before.nonLoopback + ' non-loopback peers across ' + before.watched + ' process IDs');
  const gateway = transport(origin, ca, options.requestTimeout);
  const inbox = transport(proof.mailpit);
  const call = async (method, path, request = {}) => {
    await assertLive();
    const response = await gateway(method, path, { ...request, headers: { Origin: origin, ...request.headers } });
    await assertLive();
    return response;
  };
  const mail = async (method, path) => {
    await assertLive();
    return inbox(method, path);
  };
  const capabilities = expect(await call('GET', '/api/capabilities'), 200, 'capabilities');
  check(capabilities?.auth_mode === 'email-cookie' && capabilities.demo_accounts_enabled === false &&
    capabilities.registration_available === false && capabilities.invite_required === true &&
    capabilities.public_registration_available === proof.isolation.public_registration_available,
    'gateway does not match the invite-only 2.0 email-cookie profile');
  expect(await mail('GET', '/api/v1/messages?limit=1'), 200, 'isolated Mailpit API');
  return { origin, ca, call, mail, audit, assertLive, marker, capabilities, run: token() };
}

export async function finishAudit(env) {
  try {
    const { watched, nonLoopback } = await env.audit();
    console.log('PASS end TCP snapshot: ' + nonLoopback + ' non-loopback peers across ' + watched + ' process IDs');
  } finally {
    console.log('NOT VERIFIED continuous server egress, short-lived TCP, UDP, child processes, provider delivery or payment audit');
  }
}

const roles = new Set(['race', 'locked', 'browser', 'browser-workflow', 'closed-new', 'invite-peer-a', 'invite-peer-b',
  'invite-proof', 'expired', 'joint-owner', 'joint-peer', 'joint-windows', 'path-b-web']);
export function syntheticAddress(env, role) {
  if (role === 'operator') return operatorAddress;
  check(roles.has(role) && /^[a-f0-9]{32}$/.test(env.run) && /^[a-f0-9]{32}$/.test(env.marker),
    'unmarked test identity');
  return 'e2e-' + env.marker.slice(0, 8) + '-' + env.run + '-' + role + '@example.test';
}

export async function mailbox(env, role) {
  const email = syntheticAddress(env, role);
  const list = expect(await env.mail('GET', '/api/v1/messages?limit=250'), 200, 'Mailpit message list');
  const empty = list?.messages === null && list.count === 0;
  check(empty || Array.isArray(list?.messages), 'Mailpit message list shape');
  return (list.messages ?? []).filter(m => {
    const recipients = m.To ?? [];
    if (!recipients.some(to => to.Address?.toLowerCase() === email)) return false;
    check(recipients.length === 1 && !m.Cc?.length && !m.Bcc?.length, 'Mailpit message recipient out of test account scope');
    return true;
  });
}

export async function mailCode(env, role, excluded = new Set()) {
  return eventually(async () => {
    const hits = (await mailbox(env, role)).filter(m => !excluded.has(m.ID));
    if (!hits.length) return null;
    check(hits.length === 1 && /^[\w-]{1,128}$/.test(hits[0].ID), 'ambiguous Mailpit delivery');
    const message = expect(await env.mail('GET', '/api/v1/message/' + hits[0].ID), 200, 'Mailpit message');
    const code = /sign-in code is ([0-9]{6})\./i.exec(message?.Text ?? '')?.[1];
    check(code, 'Mailpit message did not contain expected six-digit body');
    return { code, id: hits[0].ID };
  }, 'Mailpit delivery');
}

export function sessionFields(session, points = session?.balance_points, expectedMinor) {
  check(session && typeof session.tenant_id === 'string' && session.tenant_id.length > 0 &&
    typeof session.display_name === 'string' && session.display_name.trim() &&
    session.demo === false && session.unit === 'points' &&
    Number.isSafeInteger(points) && points >= 0 && session.balance_points === points && session.available_points === points &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(session.expires_at) &&
    Date.parse(session.expires_at) > Date.now() &&
    !Object.keys(session).some(key => /token|cookie|credential/i.test(key)), 'session fields or point balance');
  if (session.precision !== undefined) {
    const p = session.precision;
    check(p && typeof p === 'object' && p.unit === 'point_minor' && p.scale === 100 &&
      Number.isSafeInteger(p.balance_minor) && p.balance_minor >= 0 &&
      Number.isSafeInteger(p.available_minor) && p.available_minor >= 0 &&
      Number.isSafeInteger(p.held_minor) && p.held_minor >= 0 &&
      Math.floor(p.balance_minor / 100) === session.balance_points &&
      Math.floor(p.available_minor / 100) === session.available_points &&
      (expectedMinor === undefined || (p.balance_minor === expectedMinor && p.available_minor === expectedMinor)),
    'session precision balance fields');
  }
}

export function extractCookie(response) {
  const cookies = response.headers['set-cookie'] ?? [];
  const matching = cookies.filter(cookie => cookie.startsWith(cookieName + '='));
  check(matching.length === 1, 'one session cookie required');
  const [pair, ...attrs] = matching[0].split(';').map(part => part.trim().toLowerCase());
  check(pair.length > cookieName.length + 1 && ['secure', 'httponly', 'samesite=lax', 'path=/'].every(attr =>
    attrs.includes(attr)) && !attrs.some(attr => attr.startsWith('domain=')) &&
    attrs.some(attr => /^max-age=[1-9][0-9]*$/.test(attr)), 'host-only persistent secure session cookie policy');
  return matching[0].split(';', 1)[0];
}

export function safeFailure(error) {
  const code = /^E[A-Z0-9_]{1,40}$/.test(error?.code ?? '') ? error.code : 'unclassified';
  console.error(error instanceof CheckError ? 'FAIL ' + error.message : 'FAIL unexpected runtime error (' + code + ')');
  process.exitCode = 1;
}

