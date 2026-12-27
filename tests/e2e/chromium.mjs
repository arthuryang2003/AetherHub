import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { createHash, X509Certificate } from 'node:crypto';
import { connect } from 'node:tls';
import { writeFile, readFile, access, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { CheckError, check, eventually, loopbackOrigin, modelFixtureOrigin, outputDirectory, sleep } from './common.mjs';

async function executable() {
  const paths = [
    process.env.AETHER_E2E_CHROME,
    'C:/Program Files/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    '/usr/bin/chromium',
  ].filter(Boolean);
  for (const path of paths) {
    if (await access(path).then(() => true, () => false)) return path;
  }
  throw new CheckError('local Chromium executable unavailable');
}

function tlsPin({ origin, ca }) {
  const address = new URL(origin);
  return new Promise((accept, reject) => {
    const socket = connect({ host: address.hostname, port: Number(address.port), ca, rejectUnauthorized: true }, () => {
      const raw = socket.getPeerCertificate().raw;
      if (!raw) reject(new CheckError('local TLS public key missing'));
      else {
        const spki = new X509Certificate(raw).publicKey.export({ type: 'spki', format: 'der' });
        accept(createHash('sha256').update(spki).digest('base64'));
      }
      socket.end();
    });
    socket.setTimeout(5000, () => socket.destroy(new Error('timeout')));
    socket.on('error', () => reject(new CheckError('TLS pin requires a trusted isolated certificate')));
  });
}

function denyProxy() {
  let requests = 0;
  const server = createServer((_, response) => {
    requests++;
    response.writeHead(403).end();
  });
  server.on('connect', (_, socket) => { requests++; socket.destroy(); });
  return new Promise((accept, reject) => {
    server.once('error', () => reject(new CheckError('could not bind browser deny proxy')));
    server.listen(0, '127.0.0.1', () => {
      accept({ requests: () => requests, port: server.address().port, close: () => server.close() });
    });
  });
}

export async function launch(env, { modelFixture = false } = {}) {
  if (modelFixture) check(env.origin === modelFixtureOrigin && typeof env.assertLive === 'function',
    'audited model fixture browser origin required');
  const origin = new URL(modelFixture ? modelFixtureOrigin : loopbackOrigin(env.origin, 'https'));
  const bin = await executable();
  const pin = await tlsPin(env);
  const dir = await outputDirectory('browser-profile-');
  const proxy = await denyProxy();
  const inherited = Object.fromEntries(Object.entries(process.env).filter(([key]) =>
    !/^(TMP|TEMP|TMPDIR|SSLKEYLOGFILE|CHROME_LOG_FILE|CHROME_HEADLESS|PLAYWRIGHT.*|CHROME_DEVEL_SANDBOX)$/i.test(key)));
  const child = spawn(bin, [
    '--headless=new', '--remote-debugging-port=0', '--remote-debugging-address=127.0.0.1',
    '--user-data-dir=' + dir, '--disk-cache-dir=' + join(dir, 'cache'),
    '--crash-dumps-dir=' + dir, '--disable-breakpad', '--disable-crash-reporter',
    '--no-first-run', '--no-default-browser-check', '--disable-extensions',
    '--disable-component-update', '--disable-background-networking', '--disable-sync',
    '--metrics-recording-only', '--disable-domain-reliability', '--disable-features=MediaRouter,OptimizationHints,Translate',
    '--disable-quic', '--dns-prefetch-disable', '--disable-preconnect',
    '--force-webrtc-ip-handling-policy=disable_non_proxied_udp',
    '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE ' + origin.hostname,
    '--proxy-bypass-list=<-loopback>;' + origin.host,
    '--proxy-server=http://127.0.0.1:' + proxy.port,
    '--ignore-certificate-errors-spki-list=' + pin,
    'about:blank',
  ], { stdio: 'ignore', env: { ...inherited, TMP: dir, TEMP: dir, TMPDIR: dir }, windowsHide: true });

  let stopped = false, ws;
  const exited = new Promise(resolve => {
    for (const event of ['error', 'exit']) child.once(event, () => { stopped = true; resolve(); });
  });
  async function removeProfile() {
    try {
      await rm(dir, { recursive: true, force: true, maxRetries: 12, retryDelay: 250 });
    } catch {
      throw new CheckError('temporary browser profile still locked under tests/e2e/.local');
    }
  }
  try {
    const debug = await eventually(async () => {
      check(!stopped, 'Chromium process exited before opening CDP');
      const info = await readFile(join(dir, 'DevToolsActivePort'), 'utf8').catch(() => '');
      const [port, socket] = info.trim().split(/\r?\n/);
      return /^\d{1,5}$/.test(port ?? '') && /^\/devtools\/browser\/[a-f0-9-]+$/.test(socket ?? '')
        ? 'ws://127.0.0.1:' + port + socket : null;
    }, 'Chromium CDP start', 20000);
    ws = new WebSocket(debug);
    await Promise.race([
      new Promise((resolve, reject) => {
        ws.addEventListener('open', resolve, { once: true });
        ws.addEventListener('error', () => reject(new CheckError('could not open Chromium CDP')), { once: true });
      }),
      sleep(5000, null, { ref: false }).then(() => { throw new CheckError('Chromium CDP connection timed out'); }),
    ]);

    let sequence = 0, violations = 0;
    const waiting = new Map(), listeners = new Map();
    function send(method, params = {}, sessionId) {
      return new Promise((resolve, reject) => {
        const id = ++sequence;
        const timeout = setTimeout(() => {
          waiting.delete(id);
          reject(new CheckError('CDP timed out for ' + method));
        }, 15000);
        timeout.unref();
        waiting.set(id, { resolve, reject, method, timeout });
        if (ws.readyState !== WebSocket.OPEN) {
          clearTimeout(timeout);
          waiting.delete(id);
          return reject(new CheckError('CDP connection closed'));
        }
        ws.send(JSON.stringify({ id, method, params, sessionId }));
      });
    }
    ws.addEventListener('message', ({ data }) => {
      const event = JSON.parse(data);
      if (event.id) {
        const item = waiting.get(event.id);
        if (!item) return;
        waiting.delete(event.id);
        clearTimeout(item.timeout);
        if (event.error) item.reject(new CheckError('CDP failed for ' + item.method));
        else item.resolve(event.result);
      } else listeners.get(event.sessionId)?.(event);
    });
    ws.addEventListener('close', () => {
      for (const item of waiting.values()) {
        clearTimeout(item.timeout);
        item.reject(new CheckError('CDP closed while waiting for ' + item.method));
      }
      waiting.clear();
    });

    async function context({ persistent = false } = {}) {
      const browserContextId = persistent ? undefined : (await send('Target.createBrowserContext')).browserContextId;
      async function page() {
        const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
        const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
        const cdp = (method, params) => send(method, params, sessionId);
        const events = [];
        const loss = { armed: false, submissions: 0, dropped: 0, matched: 0 };
        let submissionKey;
        const header = (headers, name) => Object.entries(headers)
          .find(([key]) => key.toLowerCase() === name)?.[1];
        const track = (url, method) => {
          try {
            const { origin, pathname } = new URL(url);
            if (origin === env.origin) events.push({ method, pathname });
          } catch { /* Skip non-network navigation. */ }
        };

        listeners.set(sessionId, ({ method, params }) => {
          if (method === 'Network.requestWillBeSent') track(params.request.url, params.request.method);
          if (method === 'Network.responseReceived') {
            const response = params.response;
            const url = new URL(response.url);
            if (url.origin === env.origin) {
              const event = { pathname: url.pathname, status: response.status };
              if (url.pathname === '/api/auth/email/start' && response.status === 429) {
                event.retryAfter = Number(header(response.headers, 'retry-after'));
              }
              events.push(event);
            }
          }
          if (method === 'Fetch.requestPaused') {
            const url = new URL(params.request.url);
            const allowed = url.origin === env.origin;
            if (!allowed) violations++;
            const responseStage = params.responseStatusCode !== undefined || params.responseErrorReason !== undefined;
            const submission = loss.armed && allowed && url.pathname === '/api/runs' && params.request.method === 'POST';
            const key = header(params.request.headers, 'idempotency-key');
            if (submission && !responseStage) {
              loss.submissions++;
              if (loss.submissions === 1) submissionKey = key;
            }
            if (loss.armed && !responseStage && allowed && url.pathname === '/api/runs/by-idempotency-key' &&
              params.request.method === 'GET' && submissionKey && key === submissionKey) loss.matched++;
            const drop = submission && params.responseStatusCode === 201 && loss.dropped === 0;
            if (drop) loss.dropped++;
            (async () => {
              let blocked = !allowed || drop;
              if (!blocked && !responseStage && env.assertLive) {
                try { await env.assertLive(); }
                catch { violations++; blocked = true; }
              }
              const command = blocked ? 'Fetch.failRequest' : 'Fetch.continueRequest';
              try {
                await cdp(command, { requestId: params.requestId, ...(blocked ? { errorReason: 'BlockedByClient' } : {}),
                  ...(submission && !responseStage && !blocked ? { interceptResponse: true } : {}) });
              } catch {
                if (blocked) violations++;
              }
            })().catch(() => { violations++; });
          }
          if (method === 'Network.webSocketCreated') {
            if (new URL(params.url).origin !== env.origin.replace('https:', 'wss:')) violations++;
            else events.push({ method: 'WEBSOCKET', pathname: new URL(params.url).pathname });
          }
        });

        await Promise.all([
          cdp('Page.enable'), cdp('Runtime.enable'), cdp('Network.enable'), cdp('Fetch.enable'),
          cdp('Network.setBypassServiceWorker', { bypass: true }),
          cdp('Network.setCacheDisabled', { cacheDisabled: true }),
        ]);
        async function evaluate(expression) {
          const result = await cdp('Runtime.evaluate', {
            expression, awaitPromise: true, returnByValue: true, userGesture: true,
          });
          return result.exceptionDetails ? undefined : result.result.value;
        }

        return {
          cdp, evaluate, events, url: () => evaluate('location.pathname'),
          dropRunReceipt: () => { loss.armed = true; },
          receiptLoss: () => ({ submissions: loss.submissions, dropped: loss.dropped, matched: loss.matched }),
          front: () => cdp('Page.bringToFront'),
          size: (width, height) => cdp('Emulation.setDeviceMetricsOverride', {
            width, height, deviceScaleFactor: 1, mobile: width < 600,
          }),
          reduce: () => cdp('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] }),
          async goto(path) {
            check(/^\/(?!\/)[^\r\n\\]*$/.test(path), 'unsafe browser navigation');
            const target = new URL(path, env.origin);
            check(target.origin === env.origin, 'browser navigation left test origin');
            const result = await cdp('Page.navigate', { url: target.href });
            check(!result.errorText, 'browser navigation failed');
            await eventually(() => evaluate('location.href === ' + JSON.stringify(target.href) + ' && document.readyState === "complete"'),
              'browser document ready');
          },
          async key(key, modifiers = 0) {
            const codes = { Enter: 13, Escape: 27, Tab: 9, Home: 36, End: 35, ArrowLeft: 37, ArrowRight: 39, a: 65 };
            const code = key.length === 1 ? 'Key' + key.toUpperCase() : key;
            const payload = { key, code, modifiers, windowsVirtualKeyCode: codes[key] };
            await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...payload });
            if (key === 'Enter' && modifiers === 0) {
              await cdp('Input.dispatchKeyEvent', { type: 'char', text: '\r', unmodifiedText: '\r', ...payload });
            }
            await cdp('Input.dispatchKeyEvent', { type: 'keyUp', ...payload });
          },
          text: text => cdp('Input.insertText', { text }),
          async click(selector) {
            const value = await eventually(() => evaluate('(() => { const e = document.querySelector(' + JSON.stringify(selector) +
              '); if (!e?.getClientRects().length || e.disabled) return null; e.scrollIntoView({block:"nearest"}); const r=e.getBoundingClientRect(); ' +
              'return {x:r.x+r.width/2,y:r.y+r.height/2}; })()'), 'visible clickable control');
            for (const type of ['mousePressed', 'mouseReleased']) await cdp('Input.dispatchMouseEvent', {
              type, ...value, button: 'left', clickCount: 1,
            });
          },
          async paste(text) {
            const delivered = await evaluate(`(() => {
              const data = new DataTransfer();
              data.setData('text/plain', ${JSON.stringify(text)});
              return !document.activeElement.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: data }));
            })()`);
            check(delivered, 'application did not handle the paste event');
          },
          async screenshot(path) {
            // Hide form inputs and any element marked sensitive before the image is captured.
            const masked = await evaluate('(() => {const s=document.createElement("style");s.id="e2e-shot-mask";' +
              's.textContent="input,textarea,[contenteditable],[data-e2e-sensitive]{visibility:hidden !important}";document.head.append(s);return true})()');
            check(masked, 'screenshot masking failed');
            try {
              const shot = await cdp('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
              await writeFile(path, Buffer.from(shot.data, 'base64'));
            } finally {
              await evaluate('document.getElementById("e2e-shot-mask")?.remove()');
            }
          },
          sessionCookies: async () => (await send('Storage.getCookies', { browserContextId })).cookies,
          async close() {
            await send('Target.closeTarget', { targetId });
            listeners.delete(sessionId);
          },
        };
      }
      return { page, dispose: () => browserContextId && send('Target.disposeBrowserContext', { browserContextId }) };
    }

    return {
      context,
      traffic: () => ({ forbidden: violations, deniedProxy: proxy.requests() }),
      async close() {
        void send('Browser.close').catch(() => {});
        await Promise.race([exited, sleep(5000, null, { ref: false })]);
        if (!stopped) { child.kill(); await Promise.race([exited, sleep(5000, null, { ref: false })]); }
        ws.close();
        proxy.close();
        await removeProfile();
      },
    };
  } catch (error) {
    if (!stopped) { child.kill(); await Promise.race([exited, sleep(5000, null, { ref: false })]); }
    ws?.close();
    proxy.close();
    try {
      await removeProfile();
    } catch (cleanup) {
      console.error(cleanup.message);
    }
    throw error;
  }
}

