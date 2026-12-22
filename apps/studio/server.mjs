import { createServer } from 'node:http';
import { timingSafeEqual } from 'node:crypto';
import { mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = dirname(fileURLToPath(import.meta.url));
const files = new Map([
  ['/', ['index.html', 'text/html; charset=utf-8']],
  ['/studio.css', ['studio.css', 'text/css; charset=utf-8']],
  ['/studio.js', ['studio.js', 'application/javascript; charset=utf-8']],
]);
const limit = 96 * 1024;
const maxText = 4000;
const runID = /^[A-Za-z0-9_-]{1,100}$/;

class HttpError extends Error {
  constructor(status, code, message) { super(message); this.status = status; this.code = code; }
}
function fail(status, code, message) { throw new HttpError(status, code, message); }
function send(res, status, payload) {
  res.writeHead(status, { 'content-type': 'application/json; charset=utf-8' });
  res.end(JSON.stringify(payload));
}
function httpOrigin(raw, label) {
  const url = new URL(raw);
  if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.href !== `${url.origin}/`) {
    throw new Error(`${label} must be an HTTP(S) origin without path, query or credentials`);
  }
  return url.origin;
}
function authorized(req, expected) {
  const candidate = req.headers['x-runtime-secret'];
  if (!expected || typeof candidate !== 'string' || req.headers.origin !== undefined || req.headers['sec-fetch-site'] !== undefined) return false;
  const actual = Buffer.from(candidate);
  return actual.length === expected.length && timingSafeEqual(actual, expected);
}
async function readBody(stream) {
  const chunks = [];
  let size = 0;
  for await (const chunk of stream) {
    size += chunk.length;
    if (size > limit) fail(413, 'body_too_large', 'Request body exceeds limit');
    chunks.push(chunk);
  }
  let result;
  try { result = JSON.parse(Buffer.concat(chunks).toString('utf8')); } catch { fail(400, 'invalid_json', 'Invalid JSON body'); }
  if (result === null || typeof result !== 'object' || Array.isArray(result)) fail(400, 'invalid_json', 'Expected a JSON object');
  return result;
}
async function requestBody(req) {
  if (!/^application\/json(?:\s*;|$)/i.test(req.headers['content-type'] ?? '')) fail(415, 'unsupported_media_type', 'Expected application/json');
  if (Number(req.headers['content-length']) > limit) fail(413, 'body_too_large', 'Request body exceeds limit');
  return readBody(req.iterator({ destroyOnReturn: false }));
}
function validSdp(sdp) { return typeof sdp === 'string' && /^v=0\r?\n/.test(sdp) && sdp.length <= 64 * 1024; }
function openStore(path) {
  const runs = new Map();
  let healthy = true;
  try {
    const previous = JSON.parse(readFileSync(path, 'utf8'));
    if (!Array.isArray(previous)) throw new Error('Invalid Studio state');
    for (const [id, { phase, sid, stopped, releasedAt }] of previous) {
      if (!runID.test(id) || !['empty', 'attempted', 'bound'].includes(phase) || typeof stopped !== 'boolean' ||
          (phase === 'bound' && (typeof sid !== 'string' || !sid || sid.length > 256)) ||
          (releasedAt !== undefined && (!stopped || typeof releasedAt !== 'string' || !Number.isFinite(Date.parse(releasedAt))))) {
        throw new Error('Invalid Studio state');
      }
      runs.set(id, { phase, sid, stopped, releasedAt });
    }
  } catch (error) { if (error.code !== 'ENOENT') throw error; }
  return {
    runs,
    get healthy() { return healthy; },
    save() {
      if (!healthy) fail(503, 'runtime_state_unavailable', 'Runtime state unavailable');
      try {
        mkdirSync(dirname(path), { recursive: true });
        const temp = `${path}.tmp`;
        writeFileSync(temp, JSON.stringify([...runs].map(([id, { phase, sid, stopped, releasedAt }]) => [id, { phase, sid, stopped, releasedAt }])), { mode: 0o600, flush: true });
        renameSync(temp, path);
      } catch {
        healthy = false;
        fail(503, 'runtime_state_unavailable', 'Runtime state unavailable');
      }
    },
  };
}

export function createStudio({ platformOrigin = 'http://localhost:3000', runtimeSecret = '', liveTalkingURL = '',
  statePath = resolve(root, 'data/studio-runtime.json'), timeoutMs = 12000, access = 'both' } = {}) {
  const parent = httpOrigin(platformOrigin, 'PLATFORM_ORIGIN');
  const secret = runtimeSecret ? Buffer.from(runtimeSecret) : null;
  const upstream = liveTalkingURL ? httpOrigin(liveTalkingURL, 'LIVETALKING_URL') : null;
  if (!['both', 'public', 'private'].includes(access)) throw new Error('Invalid Studio access mode');
  const store = secret && upstream && access !== 'public' ? openStore(statePath) : null;
  const staticFiles = new Map([...files].map(([url, [file, contentType]]) => [url, [readFileSync(resolve(root, 'public', file)), contentType]]));
  staticFiles.set('/studio-config.js', [`globalThis.STUDIO_PLATFORM_ORIGIN = ${JSON.stringify(parent)};`, 'application/javascript; charset=utf-8']);

  async function call(path, payload) {
    try {
      const response = await fetch(new URL(path, upstream), {
        method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(payload),
        redirect: 'error', signal: AbortSignal.timeout(timeoutMs),
      });
      if (!response.ok || !response.body || Number(response.headers.get('content-length')) > limit) {
        await response.body?.cancel();
        throw Error();
      }
      return await readBody(response.body);
    } catch {
      fail(502, 'upstream_unavailable', 'LiveTalking did not return a usable response');
    }
  }

  async function media(id, action, body) {
    let run = store.runs.get(id);
    if (action === 'stop') {
      if (!run) { run = { phase: 'empty', stopped: false }; store.runs.set(id, run); }
      run.stopped = true;
      try { if (store.healthy) store.save(); } catch {
        // Still contain the in-memory session. An unavailable store cannot produce a release receipt.
      }
      // Wait for any earlier offer or speech command. It may already be on the wire.
      await run.inflight?.catch(() => {});
      if (run.releasedAt && store.healthy) return { released: true, released_at: run.releasedAt };
      const recordRelease = () => {
        if (!store.healthy) return { released: false };
        run.releasedAt = new Date().toISOString();
        store.save();
        return { released: true, released_at: run.releasedAt };
      };
      if (run.phase === 'empty') return recordRelease();
      if (!run.sid) return { released: false };
      if (!run.stopInFlight) {
        run.stopInFlight = (async () => {
          const reply = await call('/interrupt_talk', { sessionid: run.sid }).catch(() => null);
          // At the pinned ref this exact error attests the mapped media session is
          // no longer registered. A successful interrupt does NOT release media.
          // This is not a GPU provider billing/termination receipt.
          if (reply?.code === -1 && reply.msg === 'session not found') return recordRelease();
          return { released: false };
        })().finally(() => { run.stopInFlight = null; });
      }
      return await run.stopInFlight;
    }
    if (!store.healthy) fail(503, 'runtime_state_unavailable', 'Runtime state unavailable');
    if (run?.stopped) fail(409, 'run_stopped', 'Media run has stopped');
    if (run?.inflight) fail(409, 'media_busy', 'A media command is in progress');
    if (action === 'offer') {
      if (body.type !== 'offer' || !validSdp(body.sdp)) fail(400, 'invalid_offer', 'Expected a WebRTC SDP offer');
      if (run) fail(409, 'offer_already_attempted', 'Only one offer attempt is allowed per run');
      run = { phase: 'attempted', stopped: false };
      store.runs.set(id, run);
      // Write before network I/O. A timeout or restart never allows a second allocation.
      store.save();
      run.inflight = (async () => {
        const answer = await call('/offer', { sdp: body.sdp, type: 'offer' });
        if (answer.type !== 'answer' || !validSdp(answer.sdp) || typeof answer.sessionid !== 'string' || !answer.sessionid || answer.sessionid.length > 256) {
          fail(502, 'invalid_upstream_answer', 'LiveTalking did not accept the offer');
        }
        run.sid = answer.sessionid;
        run.phase = 'bound';
        store.save();
        if (run.stopped) fail(409, 'run_stopped', 'Media run stopped during signaling');
        return { sdp: answer.sdp, type: 'answer' };
      })();
    } else {
      if (!run?.sid) fail(409, 'peer_not_created', 'Connect the media peer first');
      const text = typeof body.text === 'string' ? body.text.trim() : '';
      if (action === 'speak' && (!text || text.length > maxText)) fail(400, 'invalid_text', 'Speech text must contain 1–4000 characters');
      run.inflight = (async () => {
        const response = action === 'speak'
          ? await call('/human', { sessionid: run.sid, type: 'echo', text, interrupt: false })
          : await call('/interrupt_talk', { sessionid: run.sid });
        if (response.code !== 0) fail(502, 'upstream_rejected', 'LiveTalking did not accept the media command');
        if (run.stopped) fail(409, 'run_stopped', 'Media run stopped during command');
        return { ok: true };
      })();
    }
    try { return await run.inflight; } finally { run.inflight = null; }
  }

  return createServer({ requestTimeout: 20000, headersTimeout: 10000, maxHeaderSize: 8192 }, async (req, res) => {
    res.setHeader('x-content-type-options', 'nosniff');
    res.setHeader('referrer-policy', 'no-referrer');
    res.setHeader('permissions-policy', 'camera=(), microphone=(), geolocation=()');
    res.setHeader('cache-control', 'no-store');
    try {
      const path = (req.url ?? '').split('?', 1)[0];
      if (path.startsWith('/internal/') && access !== 'public') {
        if (!authorized(req, secret)) fail(403, 'forbidden', 'Runtime access denied');
        if (req.method === 'GET' && path === '/internal/runtime') {
          send(res, 200, { live_available: !!store?.healthy });
          return;
        }
        const match = /^\/internal\/runs\/([A-Za-z0-9_-]{1,100})\/(offer|speak|interrupt|stop)$/.exec(path);
        if (match && req.method === 'POST') {
          if (!store) fail(503, 'live_unavailable', 'LiveTalking is not configured');
          const hasBody = req.headers['transfer-encoding'] !== undefined || Number(req.headers['content-length']) > 0;
          const body = match[2] === 'stop' && !hasBody ? {} : await requestBody(req);
          send(res, 200, await media(match[1], match[2], body));
          return;
        }
      }
      if (access !== 'private' && (req.method === 'GET' || req.method === 'HEAD') && staticFiles.has(path)) {
        res.setHeader('content-security-policy', `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; media-src 'self' blob:; base-uri 'none'; form-action 'none'; frame-ancestors ${parent}`);
        const [body, contentType] = staticFiles.get(path);
        res.writeHead(200, { 'content-type': contentType, 'content-length': Buffer.byteLength(body) });
        res.end(req.method === 'HEAD' ? undefined : body);
        return;
      }
      fail(404, 'not_found', 'Not found');
    } catch (error) {
      if (res.destroyed) return;
      const e = error instanceof HttpError ? error : new HttpError(500, 'internal_error', 'Unexpected Studio error');
      send(res, e.status, { error: { code: e.code, message: e.message } });
    }
  });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const port = Number(process.env.PORT ?? 3001);
  const host = process.env.HOST ?? '127.0.0.1';
  const access = process.env.STUDIO_ACCESS ?? 'both';
  createStudio({ platformOrigin: process.env.PLATFORM_ORIGIN, runtimeSecret: process.env.RUNTIME_SECRET,
    liveTalkingURL: process.env.LIVETALKING_URL, statePath: process.env.STUDIO_STATE_PATH, access })
    .listen(port, host, () => console.log(`AetherHub Studio (${access}) listening on ${host}:${port}`));
}
