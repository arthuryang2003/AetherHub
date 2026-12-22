const channel = 'aether-studio-v1';
const platformOrigin = globalThis.STUDIO_PLATFORM_ORIGIN;
const framed = window.parent !== window && typeof platformOrigin === 'string' && location.origin !== platformOrigin;
const byID = (id) => document.getElementById(id);
const stage = byID('stage');
const video = byID('video');
const caption = byID('caption');
const status = byID('status');
const controls = Object.fromEntries(['connect', 'speak', 'interrupt', 'enable-audio'].map((id) => [id, byID(id)]));
let state = { mode: 'preview', active: false, script: '', run_id: undefined };
let epoch = 0;
let sequence = 0;
let peer = null;
let stream = null;
let attempted = false;
let connected = false;
let commandBusy = false;
let mockToken = 0;
let mockActive = false;
let mockTimer;
const pending = new Map();

function send(message) { if (framed) window.parent.postMessage({ channel, ...message }, platformOrigin); }
function sayStatus(text) { status.textContent = text; }
function showCaption(text = '') { caption.textContent = text; caption.hidden = !text; }
function render() {
  const live = state.mode === 'live';
  stage.classList.toggle('live', live);
  video.hidden = !live;
  byID('feed').textContent = live ? 'WEBRTC · 真实模式' : 'MOCK · 模拟画面';
  controls.connect.hidden = !live;
  controls.connect.disabled = !state.active || !state.run_id || attempted;
  controls.speak.textContent = live ? '开始播报' : '试听脚本';
  controls.speak.disabled = !state.active || !state.script.trim() || commandBusy || (live && !connected);
  controls.interrupt.disabled = !state.active || (live ? !connected || commandBusy : !mockActive);
  controls['enable-audio'].hidden = !live || !connected || !video.muted;
}
function closePeer() {
  const existing = peer;
  peer = null;
  if (existing) {
    existing.ontrack = null;
    existing.onconnectionstatechange = null;
    existing.close();
  }
  for (const track of stream?.getTracks() ?? []) track.stop();
  stream = null;
  video.srcObject = null;
  video.muted = true;
  connected = false;
}
function stopMock() {
  mockToken++;
  clearTimeout(mockTimer);
  if (mockActive) window.speechSynthesis?.cancel();
  mockActive = false;
  stage.classList.remove('talking');
  showCaption();
}
function resetSession() {
  epoch++;
  for (const entry of pending.values()) entry.reject(new Error('state changed'));
  pending.clear();
  closePeer();
  stopMock();
  attempted = false;
  commandBusy = false;
}
function request(action, payload) {
  if (!framed || state.mode !== 'live' || !state.active || !state.run_id) return Promise.reject(new Error('inactive'));
  const id = `studio-${epoch}-${++sequence}`;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error('timeout')); }, 16000);
    pending.set(id, {
      resolve(value) { clearTimeout(timer); resolve(value); },
      reject(error) { clearTimeout(timer); reject(error); },
    });
    send({ type: 'request', id, run_id: state.run_id, action, payload });
  });
}
function acceptState(message) {
  if (!['preview', 'demo', 'live'].includes(message.mode) || typeof message.active !== 'boolean' || typeof message.script !== 'string' ||
      (message.run_id !== undefined && (typeof message.run_id !== 'string' || !message.run_id)) ||
      (message.mode === 'live' && message.active && !message.run_id)) return;
  const changed = state.active !== message.active || state.mode !== message.mode || state.run_id !== message.run_id;
  if (changed) resetSession();
  state = { mode: message.mode, active: message.active, script: message.script.slice(0, 4000), run_id: message.run_id };
  if (changed) {
    sayStatus(!state.active ? '工作台未运行 · 本地媒体已关闭' : state.mode === 'live' ? '等待连接 · 浏览器不会启用摄像头或麦克风' : '浏览器本地试听 · 非真实 WebRTC 信号');
  }
  render();
}
window.addEventListener('message', (event) => {
  if (!framed || event.origin !== platformOrigin || event.source !== window.parent) return;
  const message = event.data;
  if (!message || typeof message !== 'object' || message.channel !== channel) return;
  if (message.type === 'state') { acceptState(message); return; }
  if (message.type !== 'response' || typeof message.id !== 'string' || typeof message.ok !== 'boolean') return;
  const entry = pending.get(message.id);
  if (!entry) return;
  pending.delete(message.id);
  if (message.ok) entry.resolve(message.data);
  else entry.reject(new Error('parent command failed'));
});

function waitForIce(pc) {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve, reject) => {
    const finish = (error) => {
      clearTimeout(timer);
      pc.removeEventListener('icegatheringstatechange', check);
      pc.removeEventListener('signalingstatechange', check);
      if (error) reject(error); else resolve();
    };
    const check = () => {
      if (pc.signalingState === 'closed') finish(new Error('peer closed'));
      else if (pc.iceGatheringState === 'complete') finish();
    };
    const timer = setTimeout(() => finish(new Error('ICE gathering timed out')), 6500);
    pc.addEventListener('icegatheringstatechange', check);
    pc.addEventListener('signalingstatechange', check);
    check();
  });
}
async function connect() {
  if (controls.connect.disabled) return;
  const token = epoch;
  let offerSent = false;
  attempted = true;
  render();
  sayStatus('正在准备 WebRTC 连接…');
  try {
    const pc = new RTCPeerConnection({ iceServers: [], bundlePolicy: 'max-bundle' });
    peer = pc;
    const media = new MediaStream();
    stream = media;
    video.srcObject = media;
    video.muted = true;
    pc.addTransceiver('audio', { direction: 'recvonly' });
    pc.addTransceiver('video', { direction: 'recvonly' });
    pc.ontrack = ({ track }) => {
      if (peer !== pc) { track.stop(); return; }
      if (!media.getTracks().some(({ id }) => id === track.id)) media.addTrack(track);
      video.play().catch(() => { /* The audio button also permits an explicit play gesture. */ });
    };
    pc.onconnectionstatechange = () => {
      if (peer !== pc) return;
      if (pc.connectionState === 'connected') {
        connected = true;
        sayStatus('已连接 · 默认静音，可手动开启声音');
        render();
      } else if (['failed', 'disconnected', 'closed'].includes(pc.connectionState)) {
        closePeer();
        sayStatus('WebRTC 已断开 · 本地媒体已关闭，远端释放由工作台确认');
        render();
      }
    };
    await pc.setLocalDescription(await pc.createOffer());
    await waitForIce(pc);
    if (token !== epoch || peer !== pc) return;
    const offer = pc.localDescription;
    if (!offer || offer.type !== 'offer' || !offer.sdp) throw new Error('invalid local offer');
    offerSent = true;
    const answer = await request('offer', { sdp: offer.sdp, type: 'offer' });
    if (token !== epoch || peer !== pc) return;
    if (!answer || answer.type !== 'answer' || typeof answer.sdp !== 'string') throw new Error('invalid answer');
    await pc.setRemoteDescription({ type: 'answer', sdp: answer.sdp });
    if (token !== epoch || peer !== pc || connected) return;
    sayStatus('信令已响应 · 等待远端媒体连接…');
    setTimeout(() => {
      if (peer !== pc || connected) return;
      closePeer();
      sayStatus('WebRTC 连接超时 · 本地媒体已关闭，远端释放未确认');
      render();
    }, 12000);
  } catch {
    if (token !== epoch) return;
    closePeer();
    attempted = offerSent;
    sayStatus(offerSent ? '真实信令失败 · 本地连接已关闭，请在工作台停运' : '无法创建本地 WebRTC 连接，请检查浏览器后重试');
    render();
  }
}
function speakMock() {
  const text = state.script.trim();
  stopMock();
  const token = mockToken;
  const language = /\p{Script=Han}/u.test(text) ? 'zh' : 'en';
  const localVoice = window.speechSynthesis?.getVoices().find((voice) => voice.localService && voice.lang.toLowerCase().split(/[-_]/)[0] === language);
  if (!localVoice || typeof SpeechSynthesisUtterance !== 'function') {
    mockActive = true;
    showCaption(text);
    stage.classList.add('talking');
    sayStatus('未找到匹配的本地语音 · 正在无声演练');
    mockTimer = setTimeout(() => {
      if (mockToken !== token) return;
      stopMock();
      sayStatus('无声演练结束 · 模拟');
      render();
    }, Math.min(16000, Math.max(2500, text.length * 145)));
    render();
    return;
  }
  const utterance = new SpeechSynthesisUtterance(text);
  utterance.lang = localVoice.lang;
  utterance.voice = localVoice;
  utterance.rate = 0.92;
  function finish(message) {
    if (mockToken !== token) return;
    mockActive = false;
    stage.classList.remove('talking');
    sayStatus(message);
    render();
  }
  utterance.onstart = () => {
    if (mockToken !== token) return;
    stage.classList.add('talking');
    sayStatus('正在播放浏览器本地语音 · 模拟');
  };
  utterance.onend = () => finish('本地试听结束 · 模拟');
  utterance.onerror = () => finish('浏览器未能播放本地语音 · 仅显示台词');
  mockActive = true;
  showCaption(text);
  sayStatus('正在准备浏览器本地语音…');
  try { window.speechSynthesis.speak(utterance); } catch { finish('浏览器未能播放本地语音 · 仅显示台词'); }
  render();
}
async function command(action) {
  const token = epoch;
  const text = state.script.trim();
  commandBusy = true;
  render();
  try {
    await request(action, action === 'speak' ? { text } : {});
    if (token !== epoch) return;
    showCaption(action === 'speak' ? text : '');
    sayStatus(action === 'speak' ? '播报请求已被 LiveTalking 接收' : '打断请求已被 LiveTalking 接收 · 媒体连接保持开启');
  } catch {
    if (token !== epoch) return;
    sayStatus('LiveTalking 未确认该命令，请在工作台查看运行状态');
  } finally {
    if (token === epoch) { commandBusy = false; render(); }
  }
}
controls.connect.addEventListener('click', connect);
controls.speak.addEventListener('click', () => {
  if (!controls.speak.disabled) state.mode === 'live' ? void command('speak') : speakMock();
});
controls.interrupt.addEventListener('click', () => {
  if (controls.interrupt.disabled) return;
  if (state.mode === 'live') { void command('interrupt'); return; }
  stopMock();
  sayStatus('已打断本地试听 · 模拟');
  render();
});
controls['enable-audio'].addEventListener('click', async () => {
  if (!state.active || !connected) return;
  const token = epoch;
  video.muted = false;
  try {
    await video.play();
    if (token === epoch && connected) sayStatus('已连接 · 声音开启');
  } catch {
    if (token === epoch && connected) { video.muted = true; sayStatus('浏览器阻止播放，请重试开启声音'); }
  }
  render();
});
window.addEventListener('pagehide', () => { resetSession(); state.active = false; render(); });
window.addEventListener('pageshow', (event) => { if (event.persisted) send({ type: 'ready' }); });
render();
if (framed) send({ type: 'ready' });
else sayStatus('请从已配置的 AetherHub 工作台打开演播室');
