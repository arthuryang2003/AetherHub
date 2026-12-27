import { execFile } from 'node:child_process';
import { createHash, X509Certificate } from 'node:crypto';
import { lstat, readFile, realpath } from 'node:fs/promises';
import { isDeepStrictEqual, promisify } from 'node:util';
import { dirname, isAbsolute, join, resolve } from 'node:path';
import { approvedMarker, check, CheckError, expect, inspectListenerSockets, modelFixtureOrigin,
  probeSMTP, root, socketTable, token, transport } from './common.mjs';

export const proofFile = resolve(root, '../../deploy/.aether/v2-model-fixture/e2e-instance.json');
export const fixtureBaseDir = dirname(proofFile);
export const fixturePackage = './cmd/local-model-fixture';
export const fixtureModulePath = 'aetherhub/core/cmd/local-model-fixture';
export const fixtureTag = 'aetherhub_local_model_fixture';
export const fixtureDatabaseRole = 'aether_model_fixture';
export const modelHeader = 'x-aether-local-model-fixture';
export const listeners = Object.freeze({
  caddy: '127.0.0.3:57643', core: '127.0.0.1:57680', web: '127.0.0.1:57681',
  postgres: '127.0.0.1:57632', smtp: '127.0.0.1:57625', mailpit: '127.0.0.1:57685',
});
const inboxOrigin = 'http://' + listeners.mailpit;
const noProxy = '127.0.0.1,127.0.0.3';
const hash = value => createHash('sha256').update(value).digest('hex');
const samePath = (left, right) => process.platform === 'win32' ? left.toLowerCase() === right.toLowerCase() : left === right;
const approvedPath = (value, exact) => typeof value === 'string' && isAbsolute(value) && samePath(value, exact);

export function fixturePaths(marker) {
  const id = approvedMarker(marker);
  const runDir = join(fixtureBaseDir, 'run-' + id);
  return {
    runDir,
    caFile: join(runDir, 'caddy-data', 'pki', 'authorities', 'local', 'root.crt'),
    executable: join(runDir, 'local-model-fixture.exe'),
    pgData: join(runDir, 'pgdata'),
  };
}

export function validateProof(proof, marker, now = Date.now()) {
  const id = approvedMarker(marker);
  const paths = fixturePaths(id);
  check(proof?.instance === id, 'model fixture proof does not match the approved instance');
  const expires = Date.parse(proof.expires_at);
  check(expires > now && expires - now <= 30000, 'model fixture proof expired or lease is too long');
  check(proof.model_fixture === true && proof.origin === modelFixtureOrigin && proof.mailpit === inboxOrigin,
    'dedicated model fixture origin and Mailpit required');
  check(approvedPath(proof.ca_file, paths.caFile), 'unexpected model fixture CA path');
  check(/^[a-f0-9]{64}$/.test(proof.ca_sha256 ?? ''), 'model fixture CA digest required');
  check(/^[a-f0-9]{64}$/.test(proof.core_sha256 ?? '') &&
    proof.core_build?.sha256 === proof.core_sha256 &&
    proof.core_build?.package === fixturePackage &&
    isDeepStrictEqual(proof.core_build?.tags, [fixtureTag]) &&
    approvedPath(proof.core_build?.exe, paths.executable), 'dedicated tagged Core build proof required');
  const db = proof.database;
  check(db?.host === '127.0.0.1' && db.port === 57632 && db.name === 'aetherhub_v2' &&
    db.auth === 'scram-sha-256' && db.role === fixtureDatabaseRole, 'unexpected model fixture PostgreSQL identity');
  const pids = proof.pids;
  const names = ['launcher', 'caddy', 'core', 'web', 'postgres', 'mailpit'];
  const owners = names.map(name => pids?.[name]);
  check(owners.every(pid => Number.isSafeInteger(pid) && pid > 0 && pid <= 0xffffffff) &&
    new Set(owners).size === names.length && pids.smtp === pids.mailpit && Object.keys(pids).length === names.length + 1,
    'model fixture listener identities, including Web, are required');
  const settings = proof.isolation;
  check(settings?.tcp_loopback_listeners_verified === true && settings.invite_required === true &&
    settings.public_registration_available === true && settings.windows_artifacts_configured === false,
    'model fixture must allow invited registration with no download artifacts');
  const egress = proof.egress;
  check(egress?.http_proxy === 'http://127.0.0.1:1' && egress.https_proxy === egress.http_proxy &&
    egress.no_proxy === noProxy && egress.proxy_port_unused === true &&
    egress.smtp === listeners.smtp && egress.smtp_recipient_domain === 'example.test' &&
    egress.offline_model_adapter === true &&
    egress.os_firewall_enforced_by_launcher === false &&
    ['smtp_relay_configured', 'ses_configured', 'model_service_transport_enabled', 'model_service_inference_enabled',
      'provider_credentials_passed'].every(key => egress[key] === false), 'unexpected model fixture egress configuration');
  return proof;
}

async function readExact(path, limit, label) {
  const info = await lstat(path).catch(() => null);
  check(info?.isFile() && !info.isSymbolicLink() && info.size > 0 && info.size <= limit &&
    samePath(await realpath(path).catch(() => ''), path), label + ' missing, redirected, or invalid');
  const data = await readFile(path).catch(() => null);
  check(data?.length > 0 && data.length <= limit, label + ' unavailable');
  return data;
}

async function currentProof(marker) {
  const data = await readExact(proofFile, 16384, 'fresh managed model fixture proof');
  let proof;
  try { proof = JSON.parse(data.toString('utf8')); }
  catch { throw new CheckError('unreadable model fixture proof'); }
  return validateProof(proof, marker);
}

export function validateCA(pem, now = Date.now()) {
  let cert;
  try { cert = new X509Certificate(pem); }
  catch { throw new CheckError('invalid model fixture CA'); }
  check(/^\s*-----BEGIN CERTIFICATE-----\r?\n[A-Za-z0-9+/=\r\n]+-----END CERTIFICATE-----\s*$/.test(pem.toString('ascii')) &&
    cert.ca && cert.checkIssued(cert) && cert.verify(cert.publicKey) &&
    Date.parse(cert.validFrom) <= now && Date.parse(cert.validTo) > now, 'model fixture requires one current self-signed CA');
}

export function verifyTaggedBuild(binary, digest) {
  check(hash(binary) === digest, 'running Core executable hash differs from model fixture proof');
  // Go's inline build info has a 32-byte header and two length-prefixed strings.
  const magic = Buffer.from('\xff Go buildinf:', 'latin1');
  const offset = binary.indexOf(magic);
  check(binary.subarray(0, 2).toString() === 'MZ' && offset >= 0 && (binary[offset + 15] & 2) !== 0,
    'Windows Core executable lacks inline Go build metadata');
  let cursor = offset + 32;
  function readString() {
    let size = 0;
    for (let shift = 0; shift < 21 && cursor < binary.length; shift += 7) {
      const byte = binary[cursor++];
      size += (byte & 127) * 2 ** shift;
      if (byte < 128) {
        const end = cursor + size;
        check(end <= binary.length, 'invalid inline Go build metadata length');
        const value = binary.subarray(cursor, end).toString('utf8');
        cursor = end;
        return value;
      }
    }
    throw new CheckError('invalid inline Go build metadata');
  }
  const goVersion = readString();
  const metadata = readString();
  check(/^go1\.\d+/.test(goVersion) && metadata.includes('path\t' + fixtureModulePath + '\n') &&
    metadata.includes('\nbuild\t-tags=' + fixtureTag + '\n'), 'running Core did not use the dedicated test build tag');
}

async function processImage(pid) {
  check(process.platform === 'win32' && isAbsolute(process.env.SystemRoot ?? ''), 'Windows process inspection required');
  const powershell = join(process.env.SystemRoot, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
  try {
    const { stdout } = await promisify(execFile)(powershell, ['-NoProfile', '-NonInteractive', '-Command',
      '[Console]::OutputEncoding = [Text.Encoding]::UTF8; (Get-Process -ErrorAction Stop -Id ' + pid + ').Path'],
    { cwd: root, windowsHide: true, timeout: 12000, maxBuffer: 4096 });
    return stdout.trim();
  } catch { throw new CheckError('cannot verify the model fixture Core process image'); }
}

export function verifyHealth(responses, marker) {
  for (const response of responses) {
    check(response.status === 200 && response.headers[modelHeader] === marker, 'Core and HTTPS must prove the same live model fixture');
  }
}

export function checkPrivacyEnvironment() {
  check(!process.env.NODE_TLS_REJECT_UNAUTHORIZED, 'managed model test requires default TLS verification');
  check(!process.env.SSLKEYLOGFILE && !process.env.NODE_DEBUG && !process.env.DEBUG &&
    !process.env.NODE_V8_COVERAGE && !/--(?:tls-keylog|inspect|trace|require|import|report|diagnostic-dir)/.test(process.env.NODE_OPTIONS ?? ''),
    'disable debug and key logging');
}

export async function modelEnvironment(marker) {
  checkPrivacyEnvironment();
  const id = approvedMarker(marker);
  const paths = fixturePaths(id);
  const baseline = await currentProof(id);
  const ca = await readExact(paths.caFile, 16384, 'model fixture CA');
  validateCA(ca);
  const caDigest = hash(ca);
  check(caDigest === baseline.ca_sha256, 'model fixture CA digest differs from proof');
  const direct = transport('http://' + listeners.core);
  const https = transport(modelFixtureOrigin, ca, 15000, { modelFixture: true });
  const inbox = transport(inboxOrigin);
  const identity = ({ expires_at, ...fixed }) => fixed;
  async function assertLive() {
    const next = await currentProof(id);
    check(isDeepStrictEqual(identity(next), identity(baseline)), 'managed model fixture changed during test');
    try { for (const pid of Object.values(next.pids)) process.kill(pid, 0); }
    catch { throw new CheckError('managed model fixture process exited'); }
  }
  async function audit() {
    await assertLive();
    const result = inspectListenerSockets(await socketTable(), baseline, listeners);
    check(approvedPath(await processImage(baseline.pids.core), paths.executable), 'Core listener belongs to a different executable');
    verifyTaggedBuild(await readExact(paths.executable, 128 * 1024 * 1024, 'model fixture executable'), baseline.core_sha256);
    const pidFile = (await readExact(join(paths.pgData, 'postmaster.pid'), 16384, 'model fixture PostgreSQL PID proof')).toString();
    const [pid, data, , port] = pidFile.split(/\r?\n/);
    check(pid === String(baseline.pids.postgres) && port === '57632' && isAbsolute(data) &&
      samePath(await realpath(data).catch(() => ''), paths.pgData), 'model fixture PostgreSQL PID or data directory mismatch');
    const opts = (await readExact(join(paths.pgData, 'postmaster.opts'), 16384, 'model fixture PostgreSQL startup proof')).toString();
    check(opts.split(/[\s"]+/).includes('aetherhub.local_model_fixture=' + id), 'model fixture PostgreSQL instance setting mismatch');
    check(hash(await readExact(paths.caFile, 16384, 'model fixture CA')) === caDigest, 'model fixture CA changed');
    verifyHealth(await Promise.all([direct('GET', '/healthz'), https('GET', '/healthz')]), id);
    await assertLive();
    return result;
  }
  await audit();
  await probeSMTP('127.0.0.1', 57625);
  const call = async (method, path, { body, headers = {} } = {}) => {
    await assertLive();
    const response = await https(method, path, { body, headers: { ...headers, Origin: modelFixtureOrigin } });
    await assertLive();
    return response;
  };
  const mail = async (method, path) => {
    await assertLive();
    const response = await inbox(method, path);
    await assertLive();
    return response;
  };
  const caps = expect(await call('GET', '/api/capabilities'), 200, 'model fixture gateway capabilities');
  check(caps?.auth_mode === 'email-cookie' && caps.invite_required === true && caps.public_registration_available === true &&
    caps.registration_available === false && caps.demo_accounts_enabled === false && caps.owned_gpu_available === false,
    'gateway does not match dedicated model fixture capabilities');
  expect(await mail('GET', '/api/v1/messages?limit=1'), 200, 'model fixture Mailpit API');
  return { origin: modelFixtureOrigin, ca, call, mail, audit, assertLive, marker: id, run: token() };
}
