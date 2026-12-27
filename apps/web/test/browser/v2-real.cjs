// Runs the email and download admission UI against fresh local Core, HTTPS, PostgreSQL and Mailpit.
const assert = require('node:assert/strict');
const {spawn, spawnSync} = require('node:child_process');
const {createHash, randomUUID, X509Certificate} = require('node:crypto');
const {once} = require('node:events');
const {closeSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, statSync, writeFileSync} = require('node:fs');
const {join, resolve, sep} = require('node:path');
const {connect} = require('node:tls');
const {launch, sleep} = require('./cdp.cjs');
const {workflowRegression} = require('./workflow-regression.cjs');

const here = join(__dirname, '..', '..');
const origin = 'https://127.0.0.2:57043';
const inbox = 'http://127.0.0.1:57026';
const evidence = join(here, '.next-p3-review-evidence');
const windows = '/api/node/downloads/windows';

function profilePython() {
  const configured = process.env.AETHER_V2_PYTHON;
  if (configured && (!/^[a-z]:[\\/].+\.exe$/i.test(configured) || !statSync(configured, {throwIfNoEntry: false})?.isFile())) {
    throw new Error('AETHER_V2_PYTHON must be an absolute path to a local Python 3.10 executable.');
  }
  const exe = configured || 'py';
  const args = configured ? [] : ['-3.10'];
  const check = spawnSync(exe, [...args, '-I', '-B', '-S', '-c', 'import sys; sys.exit(sys.version_info[:2] != (3, 10))'],
    {cwd: here, windowsHide: true, stdio: 'ignore'});
  if (check.status !== 0) throw new Error('Python 3.10 is required. Check py -3.10 or set AETHER_V2_PYTHON.');
  return {exe, args};
}

function start(exe, args, filename, env) {
  const log = openSync(filename, 'wx');
  const child = spawn(exe, args, {cwd: here, env, stdio: ['ignore', log, log], windowsHide: true});
  closeSync(log);
  return child;
}

async function waitFor(test, label, limit = 12000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    const result = await test();
    if (result) return result;
    await sleep(250);
  }
  throw new Error(`Timed out: ${label}`);
}

async function mailCode(email) {
  return waitFor(async () => {
    const response = await fetch(inbox + '/api/v1/messages', {signal: AbortSignal.timeout(2000)});
    if (!response.ok) return;
    const {messages} = await response.json();
    const message = messages?.find(item => item.To?.some(to => to.Address === email));
    if (!message) return;
    const reply = await fetch(inbox + '/api/v1/message/' + encodeURIComponent(message.ID), {signal: AbortSignal.timeout(2000)});
    return reply.ok ? /sign-in code is (\d{6})\./.exec((await reply.json()).Text)?.[1] : undefined;
  }, 'isolated inbox delivered the email code');
}

async function certificatePin(ca) {
  const connection = connect({host: '127.0.0.2', port: 57043, ca: readFileSync(ca)});
  try {
    await once(connection, 'secureConnect');
    const certificate = new X509Certificate(connection.getPeerCertificate().raw);
    return createHash('sha256').update(certificate.publicKey.export({type: 'spki', format: 'der'})).digest('base64');
  } finally {
    connection.destroy();
  }
}

async function enterCode(page, email) {
  await page.until('document.activeElement?.id === "av-email"', 'email input focused');
  await page.type(email);
  await page.click('获取验证码');
  await page.until('document.activeElement?.id === "av-code"', 'email challenge shown');
  await page.type(await mailCode(email));
}

async function main() {
  const python = profilePython();
  mkdirSync(evidence, {recursive: true});
  const runtime = mkdtempSync(join(here, '.next-p3-real-'));
  const env = {...process.env, TEMP: runtime, TMP: runtime, NEXT_PUBLIC_AUTH_MODE: 'email-cookie', NEXT_TELEMETRY_DISABLED: '1',
    CORE_URL: 'http://127.0.0.1:56931', AETHER_WEB_DIST_DIR: '.next-p3-review'};
  const profile = join(runtime, 'profile');
  const proofPath = join(profile, 'e2e-instance.json');
  let web;
  let runner;
  let browser;
  try {
    // Declare the actual listener before the supervisor checks ownership and enables Web routes.
    web = start(process.execPath, [require.resolve('next/dist/bin/next'), 'start', '-H', '127.0.0.1', '-p', '57081'],
      join(evidence, randomUUID() + '-web.log'), {...env, TEMP: evidence, TMP: evidence});
    await waitFor(() => {
      assert.equal(web.exitCode, null, 'test Web exited before readiness');
      return fetch('http://127.0.0.1:57081/', {signal: AbortSignal.timeout(1000)}).then(result => result.ok, () => false);
    }, 'isolated Web');
    runner = start(python.exe, [...python.args, '-B', join(__dirname, 'v2-real-profile.py'), runtime, String(web.pid)],
      join(evidence, randomUUID() + '-profile.log'), env);
    const proof = await waitFor(() => {
      if (runner.exitCode !== null) throw new Error(`Isolated supervisor exited (${runner.exitCode}); see the profile log.`);
      return existsSync(proofPath) && JSON.parse(readFileSync(proofPath, 'utf8'));
    }, 'fresh isolation proof', 300000);
    assert.equal(proof.origin, origin);
    assert.equal(proof.mailpit, inbox);
    assert.ok(proof.pids.launcher > 0);
    if (!python.args.length) assert.equal(proof.pids.launcher, runner.pid);
    assert.equal(proof.pids.web, web.pid);
    assert.ok(Date.parse(proof.expires_at) > Date.now());
    assert.ok(resolve(proof.ca_file).startsWith(profile + sep));
    assert.equal(proof.isolation.tcp_loopback_listeners_verified, true);
    assert.equal(proof.isolation.invite_required, true);
    assert.equal(proof.isolation.windows_artifacts_configured, false);
    assert.equal(proof.egress.smtp_recipient_domain, 'example.test');
    assert.equal(proof.egress.ses_configured, false);
    assert.equal(proof.egress.provider_credentials_passed, false);
    browser = await launch(runtime, ['--proxy-server=http://127.0.0.1:1', '--disable-quic', `--ignore-certificate-errors-spki-list=${await certificatePin(proof.ca_file)}`]);

    const operator = await (await browser.context()).page();
    await operator.goto(origin);
    await operator.click('登录');
    await enterCode(operator, 'operator@example.test');
    await operator.click('登录');
    await operator.until('location.pathname === "/dashboard"', 'administrator signed in without an invitation');
    await operator.goto(origin + '/dashboard/wallet');
    await operator.click('签发邀请码');
    await operator.text('新邀请码');
    const invite = await operator.evaluate('document.body.innerText.match(/inv_[a-f0-9]{48}/)?.[0]');
    assert.ok(invite, 'administrator received an invitation');
    await operator.close();

    const context = await browser.context();
    const member = await context.page();
    await member.size(1280, 720);
    await member.goto(origin + '/download');
    await member.text('登录查看内测资格');
    const apps = await member.evaluate('fetch("/api/apps").then(response => response.json()).then(value => value.items.map(item => item.id))');
    assert.ok(apps.includes('csv-insights') && apps.includes('knowledge-digest'), 'Core exposes both offline applications');
    const catalog = await member.evaluate('fetch("/api/node/downloads").then(response => response.json())');
    assert.deepEqual(catalog, {downloads: [], internal_test_only: true});
    assert.equal(await member.evaluate(`fetch(${JSON.stringify(windows + '/terms')}).then(response => response.status)`), 401);
    await member.click('登录查看内测资格');
    await enterCode(member, `web-${randomUUID()}@example.test`);
    await member.click('登录');
    await member.text('首次注册需要邀请码，请填写后继续');
    await member.until('document.activeElement?.id === "av-invite"', 'missing invitation focused');
    await member.type(`inv_${'0'.repeat(48)}`);
    await member.click('登录');
    await member.text('邀请码无效、已过期或已使用');
    await member.until('document.activeElement?.id === "av-invite" && document.querySelector("#av-code").value.length === 6', 'invalid invitation retains the OTP');
    await member.key('a', 2);
    await member.type(invite);
    await member.click('登录');
    await member.text('当前账号暂无可下载');
    assert.equal(await member.evaluate('location.pathname'), '/download');
    assert.equal(await member.evaluate(`fetch(${JSON.stringify(windows + '/terms')}).then(response => response.status)`), 404);
    const cookie = (await context.cookies()).find(item => item.name === '__Host-aetherhub_session');
    assert.ok(cookie?.httpOnly && cookie.secure && cookie.sameSite === 'Lax');
    await member.goto(origin + '/dashboard/wallet');
    await member.text('30.00 积分');
    await member.text('尚未连接设备');
    assert.equal(await member.evaluate('!!document.querySelector("#wallet-owner-heading")'), false);
    assert.equal(await member.evaluate(`fetch('/api/owner/invites', {method: 'POST', body: '{}', headers: {'Content-Type':'application/json'}}).then(response => response.status)`), 403);
    await workflowRegression(member, origin, evidence, 'real');
    await member.until('document.querySelector(".av-top")?.innerText.includes("30.00 积分")', 'three free tasks preserve available points');
    await member.close();
    console.log('PASS real browser: local HTTPS, Core, PostgreSQL and Mailpit, owner invitation, correct OTP retained on invitation errors, 30 points, Cookie, private download empty state and member issuance denied');
    console.log('PASS real workflows: 120 Unicode code points accepted, 121 blocked before write, long CSV and original line 4 processed by Agents, zero holds and charges and read-only history');
  } finally {
    try {
      if (browser) await browser.close();
    } finally {
      try {
        if (runner) {
          const profileRun = join(profile, 'local-dev');
          if (runner.exitCode === null && existsSync(profileRun)) writeFileSync(join(profileRun, 'stop-requested'), '', {flag: 'wx'});
          await waitFor(() => runner.exitCode !== null || runner.signalCode !== null, 'supervisor shutdown', 45000);
          assert.equal(runner.exitCode, 0, 'isolated supervisor failed');
          assert.ok(!existsSync(proofPath), 'supervisor retained a stale proof');
        }
      } finally {
        if (web && web.exitCode === null) { const stopped = once(web, 'exit'); web.kill(); await stopped; }
      }
    }
  }
}

main().catch(error => { console.error(error.message); process.exitCode = 1; });
