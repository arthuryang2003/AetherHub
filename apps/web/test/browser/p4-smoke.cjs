const assert = require('node:assert/strict');
const {spawn} = require('node:child_process');
const {mkdirSync, mkdtempSync, writeFileSync} = require('node:fs');
const {join} = require('node:path');
const {launch, sleep} = require('./cdp.cjs');
const {fixture, primaryA, primaryB, sampleRun} = require('./p4-fixture.cjs');

const {build, evidence: evidencePrefix} = require('./p4-paths.cjs');
let evidence;
const corePort = 57241;
const webPort = 57242;
const origin = 'http://127.0.0.1:' + webPort;
const chat = '/dashboard/chat/gpt';
const dimensions = [[1707, 980], [1440, 900], [1280, 720], [390, 844]];
const results = [];
const select = (page, selector, value) => page.evaluate(`(() => {
  const select = document.querySelector(${JSON.stringify(selector)});
  select.value = ${JSON.stringify(value)};
  select.dispatchEvent(new Event('change', {bubbles: true}));
})()`);
const click = (page, selector) => page.evaluate(`document.querySelector(${JSON.stringify(selector)}).click()`);
const primaryAction = (page, label) => page.until(`(() => {
  const button = [...document.querySelectorAll('.av-primary-settings button')]
    .find(item => item.textContent.trim() === ${JSON.stringify(label)} && !item.disabled);
  if (!button) return false;
  button.click();
  return true;
})()`, label);
const enabled = (page, selector) => page.until(`document.querySelector(${JSON.stringify(selector)})?.disabled === false`, selector + ' enabled');
const session = async (page, actor) => {
  assert.ok((await page.cdp('Network.setCookie', {name: 'p4_fixture', value: actor, url: origin, httpOnly: true})).success);
};
const go = (page, route) => page.goto(origin + route);
const model = async page => {
  const selector = '.av-chat-model select';
  await enabled(page, selector);
  await select(page, selector, await page.evaluate(`document.querySelector('${selector}').options[1].value`));
};
const fill = async (page, selector, value) => {
  await page.focus(selector);
  await page.key('a', 2);
  await page.type(value);
};
const submit = async (page, text, keyboard = false) => {
  await enabled(page, '#av-chat-prompt');
  await fill(page, '#av-chat-prompt', text);
  await enabled(page, '.av-chat-check input');
  await click(page, '.av-chat-check input');
  await enabled(page, '.av-chat-composer button[type=submit]');
  if (keyboard) {
    await page.focus('#av-chat-prompt');
    await page.key('Enter', 2);
  } else await page.click('发送消息');
};
const writes = mock => mock.calls.filter(call => call.path.startsWith('/api/chat/conversations') && call.method !== 'GET');
const inference = mock => mock.calls.filter(call => call.path === '/api/model-inference' && call.method === 'POST');

async function visual(browser, mock) {
  const guest = await (await browser.context()).page();
  const member = await (await browser.context()).page();
  await session(member, 'alice');
  mock.binding.set('alice', primaryA);
  for (const [width, height] of dimensions) {
    const id = width + 'x' + height;
    await guest.bringToFront();
    await guest.size(width, height);
    await member.size(width, height);
    const before = mock.calls.length;
    await go(guest, '/download');
    await guest.text('Windows 内测配对界面示例');
    await guest.text('登录查看内测资格');
    await guest.gone('v2.0.44');
    assert.ok(!mock.calls.slice(before).some(call => !call.actor && call.path.startsWith('/api/node')));
    assert.ok(await guest.evaluate('document.querySelector(".av-desktop-illustration img").naturalWidth === 630'));
    await guest.shot(join(evidence, 'download-guest-' + id + '.png'));
    await member.bringToFront();
    for (const [name, route, copy] of [
      ['assistants', '/dashboard/chat', '每个助手拥有独立历史'],
      ['chat', chat, '章节示例对话'],
      ['devices', '/dashboard/devices', '合成电脑甲'],
      ['download', '/download', 'v2.0.44'],
    ]) {
      await go(member, route);
      if (name === 'chat' && width === 390) {
        await member.text('主电脑在线');
        await member.click('展开历史');
        await member.until('document.querySelector(".av-chat-history-toggle").ariaExpanded === "true"', 'mobile history expanded');
      }
      await member.text(copy);
      if (name === 'assistants') {
        assert.equal(await member.evaluate('getComputedStyle(document.querySelector(".av-assistant-grid")).gridTemplateColumns.split(" ").length'), width === 390 ? 2 : 4);
        const icons = await member.evaluate('[...document.querySelectorAll(".av-assistant-card svg")].map(svg => svg.getAttribute("class"))');
        assert.equal(new Set(icons).size, 4);
        assert.ok(!icons.some(icon => icon.includes('circle-help')));
      }
      if (name === 'chat') {
        await member.click('章节示例对话');
        await member.text('合成历史问题 1');
        await model(member);
        await member.evaluate('window.scrollTo(0, 0)');
      }
      assert.ok(await member.evaluate('document.documentElement.scrollWidth <= innerWidth + 1'), name + ' overflow at ' + id);
      await member.shot(join(evidence, name + '-' + id + '.png'));
    }
  }
  results.push('四视口助手中心、聊天、设备和匿名/已登录下载页，共 20 张截图，无横向溢出');
  await member.size(1440, 900);
  await go(member, '/download');
  await member.text('v2.0.44');
  await member.evaluate(`window.p4Downloads = []; const original = HTMLAnchorElement.prototype.click;
    HTMLAnchorElement.prototype.click = function() {if (this.download) window.p4Downloads.push(this.download); else original.call(this);};`);
  await member.click('下载 Windows 客户端');
  await member.text('合成安装协议');
  await member.focus('.av-windows-terms input[type=checkbox]');
  await member.key(' ');
  if (!await member.evaluate('document.querySelector(".av-windows-terms input[type=checkbox]").checked')) await click(member, '.av-windows-terms input[type=checkbox]');
  await member.click('同意并下载');
  await member.text('安装包已校验');
  assert.deepEqual(await member.evaluate('window.p4Downloads'), ['aether-node-windows-amd64.exe']);
  await go(member, '/?node=pair');
  await member.text('设备配对码');
  assert.ok(await member.evaluate('document.querySelector(".node-pair-input input")?.value === ""'));
  results.push('匿名无包元数据，请求获准内测包时读取条款、确认授权、校验合成字节并保留配对入口');
  await guest.close();
  await member.close();
}

async function chatFlow(browser, mock) {
  const one = await (await browser.context()).page();
  const two = await (await browser.context()).page();
  const other = await (await browser.context()).page();
  for (const page of [one,two,other]) await page.size(1440, 900);
  await session(one, 'alice');
  await session(two, 'alice');
  await session(other, 'bob');
  mock.binding.set('alice', null);
  await go(one, chat);
  await one.text('尚未指定主电脑');
  assert.ok(await one.evaluate('document.querySelector("#av-chat-prompt").disabled'));
  await model(one);
  await one.click('使用临时聊天');
  assert.ok(await one.evaluate('document.querySelector("#av-chat-prompt").disabled'));
  await one.click('确认开启临时聊天');
  await one.text('临时聊天 · 内容只留在当前页面');
  const before = writes(mock).length;
  await submit(one, '合成临时会话首问', true);
  await one.text('合成模型回复');
  assert.equal(writes(mock).length, before);
  assert.deepEqual(inference(mock).at(-1).body.messages, [{role: 'user', content: '合成临时会话首问'}]);
  assert.equal(await one.evaluate('localStorage.length + sessionStorage.length'), 0);
  assert.ok(!one.requests.some(request => /合成临时|%E5%90%88%E6%88%90/.test(request.url)));
  await one.shot(join(evidence, 'temporary-confirmed.png'));

  await go(two, '/dashboard/devices');
  await two.text('可用的 Windows 电脑');
  const deviceSelect = '.av-primary-settings select';
  await enabled(two, deviceSelect);
  assert.equal(await two.evaluate(`document.querySelector('${deviceSelect}').options.length`), 3);
  await select(two, deviceSelect, primaryA);
  await two.click('设为主电脑');
  assert.equal(mock.binding.get('alice'), null);
  await two.click('确认指定主电脑');
  await two.text('已更新主电脑');
  assert.equal(mock.binding.get('alice'), primaryA);
  await one.click('刷新主电脑状态');
  await one.click('保存本页对话到主电脑');
  assert.equal(writes(mock).length, before);
  await one.click('确认保存到主电脑');
  await one.text('主电脑已保存');
  assert.equal(writes(mock).length, before + 2);
  assert.equal(writes(mock)[before].body.title, '合成临时会话首问');
  const saved = [...mock.collection('alice', primaryA, 'gpt').values()].find(row => row.title === '合成临时会话首问');
  assert.equal(saved.messages.length, 2);

  await go(two, chat);
  await two.click('合成临时会话首问');
  await two.text('合成模型回复');
  await two.click('重命名');
  await fill(two, '.av-chat-warning input', '合成重命名对话');
  await two.click('保存标题');
  await two.text('合成重命名对话');
  assert.equal(saved.title, '合成重命名对话');

  await go(other, chat);
  await other.text('尚未指定主电脑');
  await other.gone('合成重命名对话');
  await go(two, '/dashboard/chat/gemini');
  await two.text('此助手在主电脑上还没有记录');
  await two.gone('合成重命名对话');
  await model(two);
  assert.ok(await two.evaluate('document.querySelector(".av-chat-model select").selectedOptions[0].textContent.includes("gemini-fixture")'));
  results.push('临时模式显式授权和手动保存，原始文本仅页内，第二浏览器刷新读回，账号及助手隔离');

  await go(two, chat);
  await two.click('章节示例对话');
  await two.text('合成历史问题 1');
  await two.click('加载更多消息');
  await two.text('合成历史问题 4');
  await two.click('加载更多消息');
  await two.text('合成历史问题 6');
  await two.gone('加载更多消息');
  await model(two);
  await submit(two, '合成分页后的续聊');
  await two.text('主电脑已保存');
  assert.equal(inference(mock).at(-1).body.messages.length, 9);
  assert.equal(inference(mock).at(-1).body.messages[0].content, '合成历史问题 3');
  results.push('详情分页与续聊，完整可回看历史与实际发送的最新 9 条独立处理');

  await go(one, chat);
  await one.click('合成重命名对话');
  await one.text('合成模型回复');
  await model(one);
  mock.flags.write = 'unknown';
  const inFlight = writes(mock).length;
  await submit(one, '合成掉线时的一轮');
  await one.text('落盘回执未确认');
  await one.text('主电脑离线');
  assert.equal(writes(mock).length, inFlight + 1);
  assert.equal(saved.messages.length, 4, 'fixture committed before losing its receipt');
  assert.ok(await one.evaluate('!document.querySelector(".av-chat-dialogue").innerText.includes("合成临时会话首问")'));
  await one.shot(join(evidence, 'unknown-write-offline.png'));
  mock.states.set(primaryA, 'available');
  await one.click('刷新主电脑状态');
  await one.text('主电脑在线');
  assert.equal(writes(mock).length, inFlight + 1);
  await one.click('用原操作编号继续');
  await one.text('主电脑已保存');
  assert.deepEqual(writes(mock).slice(inFlight).map(item => item.body), [writes(mock)[inFlight].body, writes(mock)[inFlight].body]);
  assert.equal(saved.messages.length, 4);
  results.push('处理中掉线、未确认回执、同原 ID 和原字段手动恢复，单次追加');

  mock.flags.write = 'conflict';
  const conflict = writes(mock).length;
  await submit(one, '合成冲突时保留的一轮');
  await one.text('会话版本已变化');
  assert.equal(writes(mock).length, conflict + 1);
  await one.text('合成冲突时保留的一轮');
  await one.click('按最新版本继续保存');
  await one.text('主电脑已保存');
  const [original, retry] = writes(mock).slice(conflict);
  assert.notEqual(original.body.operation_id, retry.body.operation_id);
  assert.equal(retry.body.expected_version, original.body.expected_version + 1);
  assert.equal(saved.messages.length, 6);

  mock.flags.inference = 'unknown';
  const beforeUnknown = inference(mock).length;
  await one.click('加载更多消息');
  await one.gone('加载更多消息');
  await submit(one, '合成供应商未知请求');
  await one.text('供应商结果未确认');
  const request = inference(mock).at(-1);
  await one.click('只读核对用量');
  await one.text('供应商结果仍未确认');
  assert.equal(inference(mock).length, beforeUnknown + 1);
  assert.ok(mock.calls.some(item => item.method === 'GET' && item.path === '/api/model-inference/' + request.body.idempotency_key));
  await one.click('清除此条输入并继续');
  mock.flags.inference = 'revision';
  await submit(one, '合成配置过期草稿');
  await one.text('模型配置版本已变化');
  assert.equal(await one.evaluate('document.querySelector("#av-chat-prompt").value'), '合成配置过期草稿');
  results.push('并发版本冲突刷新后保留文本并显式重试；供应商未知仅 GET 核对，配置过期保留草稿');

  mock.states.set(primaryA, 'paused');
  await one.click('刷新主电脑状态');
  await one.text('主电脑已暂停');
  await one.text('历史已锁定');
  await one.gone('合成重命名对话');
  mock.states.set(primaryA, 'available');
  await one.click('刷新主电脑状态');
  await one.text('合成重命名对话');
  await one.click('加载更多消息');
  await one.gone('加载更多消息');
  const beforeSwitch = writes(mock).length;
  mock.flags.write = 'switch';
  await submit(one, '合成改绑竞态草稿');
  await one.text('此助手在主电脑上还没有记录');
  await one.gone('合成改绑竞态草稿');
  assert.equal(writes(mock).length, beforeSwitch + 1);
  assert.equal(writes(mock).at(-1).guard, primaryA);
  assert.equal(mock.collection('alice', primaryB, 'gpt').size, 0);
  assert.equal(saved.messages.length, 6);

  await go(two, '/dashboard/devices');
  await two.text('合成电脑乙');
  await enabled(two, deviceSelect);
  await select(two, deviceSelect, primaryA);
  await two.click('更换主电脑');
  await two.text('历史仍保留在原电脑');
  await two.click('确认指定主电脑');
  await two.text('已更新主电脑');
  await one.click('刷新主电脑状态');
  await one.text('合成改绑竞态草稿');
  assert.equal(writes(mock).length, beforeSwitch + 1, 'the interrupted write stays manual');
  await one.click('用原操作编号继续');
  await one.text('主电脑已保存');
  assert.deepEqual(writes(mock).slice(beforeSwitch).map(call => [call.guard, call.body]), Array(2).fill([primaryA, writes(mock)[beforeSwitch].body]));
  assert.equal(saved.messages.length, 8);
  await go(two, chat);
  await two.click('合成重命名对话');
  await two.text('合成模型回复');
  await two.click('删除');
  await two.click('确认删除会话');
  await two.text('主电脑已删除会话');
  assert.ok(!mock.collection('alice', primaryA, 'gpt').has(saved.id));
  await go(two, '/dashboard/devices');
  await primaryAction(two, '取消主电脑');
  await primaryAction(two, '确认取消主电脑');
  await two.text('尚未指定主电脑');
  assert.equal(mock.binding.get('alice'), null);
  results.push('暂停锁定、改绑竞态不写入新设备、原机保留待保存操作且仅能手动续写，重命名、删除和解绑');
  await Promise.all([one.close(), two.close(), other.close()]);
}

async function partialRecovery(browser, mock) {
  const page = await (await browser.context()).page();
  await session(page, 'alice');
  await page.size(1440, 900);
  mock.binding.set('alice', primaryA);
  mock.flags.guard = false;
  const first = mock.calls.length;
  await go(page, '/dashboard/chat/general');
  await page.text('聊天保护尚未就绪');
  assert.ok(!mock.calls.slice(first).some(call => call.path.startsWith('/api/chat/conversations')));
  mock.flags.guard = true;
  mock.states.set(primaryA, 'offline');
  await page.click('刷新主电脑状态');
  await page.text('主电脑离线');
  await model(page);
  await page.click('使用临时聊天');
  await page.click('确认开启临时聊天');
  await submit(page, '合成多轮保存第一段');
  await page.text('合成模型回复');
  await submit(page, '合成多轮保存第二段');
  await page.text('合成多轮保存第二段');
  const before = writes(mock).length;
  mock.states.set(primaryA, 'available');
  await page.click('刷新主电脑状态');
  await page.click('保存本页对话到主电脑');
  mock.flags.loseAppend = 2;
  await page.click('确认保存到主电脑');
  await page.text('落盘回执未确认');
  await page.text('已收到 2 条消息的落盘回执');
  assert.equal(writes(mock).length, before + 3);
  const row = [...mock.collection('alice', primaryA, 'general').values()][0];
  assert.equal(row.messages.length, 4);
  mock.states.set(primaryA, 'available');
  await page.click('刷新主电脑状态');
  await page.click('用原操作编号继续');
  await page.text('主电脑已保存');
  assert.equal(writes(mock).length, before + 4);
  assert.deepEqual(writes(mock)[before + 2].body, writes(mock)[before + 3].body);
  assert.equal(row.messages.length, 4);

  await fill(page, '#av-chat-prompt', '合成账号切换隐私草稿');
  await session(page, 'bob');
  await page.evaluate('(() => {const channel = new BroadcastChannel("aetherhub-session"); channel.postMessage(null); channel.close();})()');
  await page.text('尚未指定主电脑');
  await page.gone('合成多轮保存第一段');
  assert.equal(await page.evaluate('document.querySelector("#av-chat-prompt").value'), '');
  results.push('旧 Core 上锁住转发；部分消息已落盘时只续写待确认批次；同页账号切换清除历史和草稿');
  await page.close();
}


const recentPicker = '.av-recent-chat-assistant select';
const recentCalls = mock => mock.calls.filter(call => call.method === 'GET' && call.path === '/api/chat/conversations' &&
  new URLSearchParams(call.url.split('?')[1]).get('limit') === '5');

async function chooseRecent(page, assistant) {
  await page.click('最近对话');
  await enabled(page, recentPicker);
  await select(page, recentPicker, assistant);
}

function delayRead(mock, matches) {
  let hit, release;
  const entered = new Promise(resolve => {hit = resolve;});
  const hold = new Promise(resolve => {release = resolve;});
  mock.flags.beforeRead = async call => {
    if (!matches(call)) return;
    mock.flags.beforeRead = undefined;
    hit(call);
    await hold;
  };
  return {
    async entered() {
      let timer;
      try {
        return await Promise.race([entered, new Promise((_, reject) => {
          timer = setTimeout(() => reject(new Error('Synthetic history request did not arrive')), 8000);
        })]);
      } finally {clearTimeout(timer);}
    },
    release() {mock.flags.beforeRead = undefined; release();},
  };
}

async function changePrimary(page, mock, node) {
  const control = '.av-primary-settings select';
  await enabled(page, control);
  await select(page, control, node);
  await primaryAction(page, mock.binding.get('alice') ? '更换主电脑' : '设为主电脑');
  await primaryAction(page, '确认指定主电脑');
  await page.until('document.querySelector(".av-primary-settings [role=status]")?.innerText.includes("主电脑在线")');
  assert.equal(mock.binding.get('alice'), node);
}

async function recentChatFlow(browser, mock) {
  const [one, two] = await Promise.all([browser.context(), browser.context()]).then(contexts => Promise.all(contexts.map(ctx => ctx.page())));
  await Promise.all([one.size(1280, 720), two.size(1280, 720), session(one, 'alice'), session(two, 'alice')]);
  mock.binding.set('alice', primaryA);
  const assistants = ['gpt', 'gemini', 'claude', 'general'];
  const titles = Object.fromEntries(assistants.map(id => [id, '合成最近 ' + id]));
  const rows = Object.fromEntries(assistants.map(id => [id, mock.seed('alice', primaryA, id, titles[id], [
    {role: 'user', content: '合成原问题 ' + id}, {role: 'assistant', content: '合成原回答 ' + id},
  ])]));
  const newTitle = '合成乙机最近会话';
  const replacement = mock.seed('alice', primaryB, 'gpt', newTitle, [{role: 'user', content: '合成乙机正文'}]);

  const initial = recentCalls(mock).length;
  mock.flags.guard = false;
  await go(one, '/dashboard');
  await one.click('最近对话');
  await one.text('聊天保护尚未就绪');
  assert.equal(await one.evaluate('document.querySelector(".av-recent-chat select").disabled'), true);
  assert.equal(recentCalls(mock).length, initial);
  mock.flags.guard = true;
  await one.evaluate('window.dispatchEvent(new Event("focus"))');
  await enabled(one, recentPicker);
  assert.equal(recentCalls(mock).length, initial, 'opening the section does not read histories');
  await select(one, recentPicker, 'gpt');
  await one.text(titles.gpt);
  assert.equal(recentCalls(mock).length, initial + 1);
  assert.equal(recentCalls(mock).at(-1).guard, primaryA);
  await one.evaluate('window.dispatchEvent(new Event("focus"))');
  await one.text(titles.gpt);
  assert.equal(recentCalls(mock).length, initial + 1, 'status rechecks do not reload lists');
  await one.shot(join(evidence, 'recent-dashboard-1280x720.png'));

  for (const id of assistants) {
    if (id !== 'gpt') {
      await chooseRecent(one, id);
      await one.text(titles[id]);
      for (const other of assistants.filter(name => name !== id)) {
        assert.equal(await one.evaluate('document.querySelector(".av-recent-chat").innerText.includes(' + JSON.stringify(titles[other]) + ')'), false);
      }
    }
    const before = inference(mock).length;
    await one.click(titles[id]);
    await one.until('location.pathname === "/dashboard/chat/' + id + '" && !location.search && !location.hash', id + ' assistant-only URL');
    await one.text('合成原回答 ' + id);
    assert.equal(await one.evaluate('document.querySelector(".av-chat-dialogue h2").innerText'), titles[id]);
    await model(one);
    assert.equal(await one.evaluate('document.querySelector(".av-chat-model select").options.length'), 2);
    assert.ok(await one.evaluate('document.querySelector(".av-chat-model select").selectedOptions[0].textContent.includes("' + id + '-fixture")'));
    assert.equal(inference(mock).length, before, 'opening a conversation is read-only');
    await submit(one, '合成最近会话续聊 ' + id);
    await one.text('合成模型回复 · ' + id + '-fixture · 第 2 轮');
    await one.text('主电脑已保存');
    assert.equal(rows[id].messages.length, 4);
    assert.deepEqual(inference(mock).at(-1).body.messages.slice(0, 2).map(turn => turn.content), ['合成原问题 ' + id, '合成原回答 ' + id]);
  }

  mock.flags.beforeRead = call => {
    if (call.id !== rows.general.id) return;
    mock.flags.beforeRead = undefined;
    return true;
  };
  await one.click('刷新历史');
  await one.text('主电脑历史连接中断');
  await chooseRecent(one, 'general');
  await one.text(titles.general);
  await one.click(titles.general);
  await one.text('合成原回答 general');
  await one.gone('主电脑历史连接中断');

  const prompt = '合成草稿保留检查';
  await fill(one, '#av-chat-prompt', prompt);
  await chooseRecent(one, 'claude');
  await one.text(titles.claude);
  await click(one, '.av-recent-chat li button');
  await one.text('当前有草稿、未保存内容或待确认操作');
  assert.ok(await one.evaluate('location.pathname.endsWith("/general")'));
  assert.equal(await one.evaluate('document.querySelector("#av-chat-prompt").value'), prompt);
  await go(two, '/dashboard/devices');
  await changePrimary(two, mock, primaryB);
  await one.evaluate('window.dispatchEvent(new Event("focus"))');
  await one.gone(titles.claude);
  await one.text('此助手在主电脑上还没有记录');
  assert.equal(await one.evaluate('document.querySelector("#av-chat-prompt").value'), '');
  await changePrimary(two, mock, primaryA);
  await one.evaluate('window.dispatchEvent(new Event("focus"))');
  await one.until('document.querySelector("#av-chat-prompt")?.value === ' + JSON.stringify(prompt), 'draft restored only on original device');
  await one.text('合成原回答 general');
  await one.focus('#av-chat-prompt');
  await one.key('a', 2);
  await one.key('Backspace');
  await go(one, '/dashboard');

  // The first browser sends a list request for A while the second browser changes the binding.
  const delayedList = delayRead(mock, call => call.assistant === 'gpt' && !call.id);
  const beforeList = recentCalls(mock).length;
  try {
    await chooseRecent(one, 'gpt');
    assert.equal((await delayedList.entered()).guard, primaryA);
    await changePrimary(two, mock, primaryB);
  } finally {delayedList.release();}
  await one.text('暂时无法读取主电脑对话');
  assert.equal(recentCalls(mock).length, beforeList + 1, 'rejected list is never retried on B');
  await one.gone(titles.gpt);
  await one.gone(newTitle);

  // The second browser rebinds after the first has navigated but before its detail request is accepted.
  await one.click('读取最近对话');
  await one.text(newTitle);
  const delayedDetail = delayRead(mock, call => call.id === replacement.id);
  try {
    await one.click(newTitle);
    assert.equal((await delayedDetail.entered()).guard, primaryB);
    await changePrimary(two, mock, primaryA);
  } finally {delayedDetail.release();}
  await one.text(titles.gpt);
  assert.ok(mock.calls.filter(call => call.path === '/api/chat/conversations/' + replacement.id).every(call => call.guard === primaryB));
  await one.gone(newTitle);
  await one.gone('合成乙机正文');

  await go(one, '/dashboard');
  await chooseRecent(one, 'gpt');
  await one.text(titles.gpt);
  for (const state of ['paused', 'offline']) {
    mock.states.set(primaryA, state);
    const count = recentCalls(mock).length;
    await one.evaluate('window.dispatchEvent(new Event("focus"))');
    await one.text(state === 'paused' ? '主电脑已暂停' : '主电脑离线');
    await one.gone(titles.gpt);
    assert.equal(recentCalls(mock).length, count);
    mock.states.set(primaryA, 'available');
    await one.evaluate('window.dispatchEvent(new Event("focus"))');
    await enabled(one, recentPicker);
    assert.equal(recentCalls(mock).length, count, 'recovery does not silently reopen the list');
    await one.click('读取最近对话');
    await one.text(titles.gpt);
  }
  await session(one, 'bob');
  await one.evaluate('(() => {const channel = new BroadcastChannel("aetherhub-session"); channel.postMessage(null); channel.close();})()');
  await one.gone(titles.gpt);
  await one.click('最近对话');
  await one.text('尚未指定主电脑');
  assert.equal(await one.evaluate('document.querySelector(".av-recent-chat select").disabled'), true);
  await session(one, 'alice');
  await go(one, '/dashboard/account');
  await chooseRecent(one, 'gpt');
  await one.text(titles.gpt);
  await one.click('退出登录');
  await one.gone(titles.gpt);
  await one.until('!document.querySelector(".av-recent-chat")', 'logout removes recent chat state');
  assert.ok(mock.calls.some(call => call.path === '/api/session' && call.method === 'DELETE'));
  await session(one, 'alice');
  await go(one, '/dashboard');
  await one.size(390, 844);
  await one.click('打开导航');
  await one.click('最近对话');
  const mobilePicker = 'dialog[open] ' + recentPicker;
  await enabled(one, mobilePicker);
  await select(one, mobilePicker, 'gpt');
  await one.text(titles.gpt);
  await one.shot(join(evidence, 'recent-mobile-390x844.png'));
  await one.click(titles.gpt);
  await one.until('!document.querySelector("dialog[open]")');
  await one.text('合成原回答 gpt');

  assert.equal(await one.evaluate('localStorage.length + sessionStorage.length'), 0);
  assert.deepEqual(await one.evaluate('Promise.all([indexedDB.databases(), caches.keys()])'), [[], []]);
  const canaries = [...Object.values(titles), newTitle, '合成乙机正文', prompt, '合成原回答 gpt'];
  assert.ok(one.requests.every(request => !canaries.some(canary => decodeURIComponent(request.url).includes(canary))));
  assert.ok(one.problems.every(problem => !canaries.some(canary => problem.includes(canary))));
  assert.ok(mock.calls.filter(call => call.path === '/api/recent').every(call => !call.body));
  results.push('侧栏按需读取并打开四个助手的指定会话，按文档中的四个型号续聊。历史连接恢复后可通过侧栏重开同一会话。双浏览器改绑拒绝旧列表和详情，草稿仅在原设备恢复。暂停、离线、退出及账号切换清除标题，手机抽屉可跳转');
  await Promise.all([one.close(), two.close()]);
}

async function history(browser, mock) {
  const page = await (await browser.context()).page();
  await session(page, 'alice');
  mock.flags.recentLimit = 1;
  await go(page, '/dashboard/runs');
  await page.click('合成数字人摘要 · 已中断');
  await page.text('会话摘要只读，无法复播');
  await page.text('资源释放未确认');
  await page.gone('已收到设备释放回执');
  await page.click('加载更多');
  await page.text('商品文案');
  assert.ok(mock.calls.some(call => call.path === '/api/recent' && call.cursor === 'recent_1'));
  await click(page, '.av-list a[href$="/' + sampleRun.id + '"]');
  await page.text('合成任务的原始输入');
  mock.flags.recent = false;
  await go(page, '/dashboard/runs');
  await page.text('数字人会话摘要暂不可用');
  await page.click('加载更多');
  await page.until(`![...document.querySelectorAll('main button')].some(button =>
    ['加载更多', '正在加载…', '重试下一页'].includes(button.textContent.trim()))`, 'ordinary tasks fallback page loaded');
  assert.ok(mock.calls.some(call => call.path === '/api/runs' && call.cursor === 'runs_1'));
  assert.ok(!mock.calls.some(call => call.path === '/api/runs' && call.cursor === 'recent_1'));
  results.push('只读数字人摘要及未确认释放，recent 游标、runs 降级游标和普通任务详情');
  await page.close();
}

async function main() {
  evidence = mkdtempSync(evidencePrefix + '-');
  console.log('P4 evidence: ' + evidence);
  const browserTemp = join(evidence, 'tmp');
  mkdirSync(browserTemp, {recursive: true});
  process.env.TEMP = browserTemp;
  process.env.TMP = browserTemp;
  process.env.TMPDIR = browserTemp;
  const mock = fixture(corePort, origin);
  const turns = Array.from({length: 6}, (_, i) => [
    {role: 'user', content: '合成历史问题 ' + (i + 1)}, {role: 'assistant', content: '合成历史回答 ' + (i + 1)},
  ]).flat();
  mock.seed('alice', primaryA, 'gpt', '章节示例对话', turns);
  await mock.start();
  let log = '';
  const next = spawn(process.execPath, [join(build, 'node_modules', 'next', 'dist', 'bin', 'next'), 'start', '-H', '127.0.0.1', '-p', String(webPort)],
    {cwd: build, env: {...process.env, CORE_URL: 'http://127.0.0.1:' + corePort, NEXT_TELEMETRY_DISABLED: '1',
      AETHER_WEB_DIST_DIR: '.next', NEXT_PUBLIC_AUTH_MODE: 'email-cookie', NEXT_PUBLIC_DISABLE_STUDIO: '1'},
    stdio: ['ignore', 'pipe', 'pipe']});
  for (const stream of [next.stdout, next.stderr]) stream.on('data', data => {log += data;});
  let browser;
  try {
    const deadline = Date.now() + 25000;
    while (!await fetch(origin, {redirect: 'error'}).then(response => response.ok).catch(() => false)) {
      if (Date.now() > deadline || next.exitCode !== null) throw new Error('独立 Web 启动失败');
      await sleep(100);
    }
    browser = await launch(evidence, ['--disable-sync', '--disable-component-update', '--disable-breakpad', '--disable-crash-reporter',
      '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']);
    await visual(browser, mock);
    await chatFlow(browser, mock);
    await partialRecovery(browser, mock);
    await history(browser, mock);
    await recentChatFlow(browser, mock);
    assert.deepEqual(mock.problems, []);
    const report = 'P4 Web · 本地合成浏览器回归\n不含真实 Core、原生节点、供应商或付款。\n\n' + results.map(result => '- ' + result).join('\n') + '\n';
    writeFileSync(join(evidence, 'report.txt'), report);
    process.stdout.write(report);
  } finally {
    if (log) writeFileSync(join(evidence, 'next-start.log'), log);
    await browser?.close();
    next.kill();
    await mock.close();
  }
}
main().catch(error => {console.error(error); process.exitCode = 1;});
