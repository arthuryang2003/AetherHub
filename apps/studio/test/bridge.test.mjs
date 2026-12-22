import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { runInNewContext } from 'node:vm';

const source = readFileSync(new URL('../public/studio.js', import.meta.url), 'utf8');
const channel = 'aether-studio-v1';
const origin = 'http://localhost:3000';
function fixture({ localVoice = true } = {}) {
  const events = new Map();
  const messages = [];
  const peers = [];
  const elements = new Map();
  let speech;
  let canceled = 0;
  const parent = { postMessage(data, target) { messages.push({ data, target }); } };
  const window = { parent, addEventListener(name, fn) { events.set(name, fn); }, speechSynthesis: {
    getVoices: () => [{ lang: 'zh-CN', localService: localVoice }],
    speak(value) { speech = value; value.onstart(); }, cancel() { canceled++; },
  } };
  function node(id) {
    if (!elements.has(id)) {
      const classes = new Set();
      const listeners = new Map();
      elements.set(id, {
        classes, listeners, muted: true, classList: { toggle(c, on) { on ? classes.add(c) : classes.delete(c); },
          add: classes.add.bind(classes), remove: classes.delete.bind(classes) },
        addEventListener(name, fn) { listeners.set(name, fn); }, play() { return Promise.resolve(); },
        click() { return listeners.get('click')(); },
      });
    }
    return elements.get(id);
  }
  class Peer {
    iceGatheringState = 'complete';
    transceivers = [];
    constructor() { peers.push(this); }
    addTransceiver(kind, init) { this.transceivers.push([kind, init.direction]); }
    async createOffer() { return { type: 'offer', sdp: 'offer-only' }; }
    async setLocalDescription(offer) { this.localDescription = offer; }
    async setRemoteDescription(answer) { this.remoteDescription = answer; }
    close() { this.isClosed = true; }
  }
  class Stream {
    tracks = [];
    getTracks() { return this.tracks; }
    addTrack(track) { this.tracks.push(track); }
  }
  runInNewContext(source, { STUDIO_PLATFORM_ORIGIN: origin, location: { origin: 'http://127.0.0.1:3001' }, window,
    document: { getElementById: node }, setTimeout: (...args) => setTimeout(...args).unref(), clearTimeout,
    RTCPeerConnection: Peer, MediaStream: Stream, SpeechSynthesisUtterance: class { constructor(text) { this.text = text; } },
  });
  return { node, peers, messages, get speech() { return speech; }, get canceled() { return canceled; },
    emit(data, overrides = {}) { events.get('message')({ origin, source: parent, data: { channel, ...data }, ...overrides }); },
    hide() { events.get('pagehide')(); },
    state(opts = {}, overrides = {}) { this.emit({ type: 'state', mode: 'preview', active: true, script: '演播室', ...opts }, overrides); },
  };
}

test('bridge ignores wrong origin and wrong source; authorized mock preview stays local and interrupt cancels speech', () => {
  const f = fixture();
  assert.equal(f.messages[0].target, origin);
  assert.equal(f.messages[0].data.type, 'ready');
  f.state({}, { origin: 'http://wrong.test' });
  f.state({}, { source: {} });
  f.state({ channel: 'wrong' });
  assert.equal(f.node('speak').disabled, true);
  f.state();
  assert.equal(f.node('speak').disabled, false);
  f.node('speak').click();
  assert.equal(f.speech.text, '演播室');
  assert.equal(f.speech.voice.localService, true);
  assert.equal(f.node('stage').classes.has('talking'), true);
  f.node('interrupt').click();
  assert.equal(f.canceled, 1);
  assert.equal(f.node('stage').classes.has('talking'), false);
  assert.equal(f.messages.length, 1);
});

test('no local voice falls back to interruptible silent rehearsal without a server command', () => {
  const f = fixture({ localVoice: false });
  f.state();
  f.node('speak').click();
  assert.equal(f.speech, undefined);
  assert.match(f.node('status').textContent, /无声演练/);
  assert.equal(f.node('interrupt').disabled, false);
  f.hide();
  assert.equal(f.node('caption').hidden, true);
  assert.equal(f.messages.length, 1);
});

test('live offer only uses parent bridge, mounts received tracks and closes the peer on inactivity', async () => {
  const f = fixture();
  f.state({ mode: 'live', run_id: 'run-1' });
  const connection = f.node('connect').click();
  await new Promise(setImmediate);
  const pc = f.peers[0];
  assert.deepEqual(pc.transceivers, [['audio', 'recvonly'], ['video', 'recvonly']]);
  const command = f.messages.at(-1);
  assert.equal(command.target, origin);
  assert.equal(command.data.type, 'request');
  assert.equal(command.data.action, 'offer');
  assert.equal(command.data.run_id, 'run-1');
  assert.equal(command.data.payload.sdp, 'offer-only');
  f.emit({ type: 'response', id: command.data.id, ok: true, data: { type: 'answer', sdp: 'unexpected' } }, { source: {} });
  assert.equal(pc.remoteDescription, undefined);
  f.emit({ type: 'response', id: command.data.id, ok: true, data: { type: 'answer', sdp: 'approved' } });
  await connection;
  assert.equal(pc.remoteDescription.sdp, 'approved');
  const track = { id: 'media-track', stop() { this.stopped = true; } };
  pc.ontrack({ track, streams: [] });
  pc.connectionState = 'connected';
  pc.onconnectionstatechange();
  assert.equal(f.node('video').srcObject.getTracks()[0], track);
  assert.equal(f.node('speak').disabled, false);
  f.state({ mode: 'live', run_id: 'run-1', active: false });
  assert.equal(pc.isClosed, true);
  assert.equal(track.stopped, true);
  assert.equal(f.node('video').srcObject, null);
  assert.equal(f.node('speak').disabled, true);
});

test('stale signaling responses cannot revive a stopped or replaced session', async () => {
  const f = fixture();
  f.state({ mode: 'live', run_id: 'run-1' });
  const connection = f.node('connect').click();
  await new Promise(setImmediate);
  const id = f.messages.at(-1).data.id;
  f.state({ mode: 'live', run_id: 'run-2' });
  f.emit({ type: 'response', id, ok: true, data: { type: 'answer', sdp: 'stale' } });
  await connection;
  assert.equal(f.peers[0].isClosed, true);
  assert.equal(f.peers[0].remoteDescription, undefined);
  assert.equal(f.node('connect').disabled, false);
});
