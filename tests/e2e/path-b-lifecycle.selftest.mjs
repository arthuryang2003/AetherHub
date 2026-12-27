import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import test from 'node:test';
import { runInNewContext } from 'node:vm';
import { assertAbandonedTurn, assertUnknownOutcome, assistant, checkTemporarySave, clickText, nativeLifecycle, parseNodeTaskLog,
  primaryStatus, recoverTemporary, saveTemporary, verifyTemporaryHistory } from './path-b-browser.mjs';

// Real child lifetimes, synthetic CLI protocol. No node executable, account, DPAPI or network.
function harness(fault = '') {
  const children = [];
  const commands = [];
  let worker;
  const driver = nativeLifecycle((name, args) => {
    assert.equal(name, 'synthetic');
    const [command] = args;
    commands.push(command);
    let code;
    if (command === 'pair') {
      code = `
        console.log('This device code expires soon. Do not share it: ABCDE-FGHJK');
        process.stdin.once('data', () => {
          if (process.argv[1] === 'pair-error') process.exit(2);
          console.log('Paired. Run the synthetic client.');
          process.stdin.destroy();
        });`;
    } else if (command === 'pause') {
      assert.deepEqual(args, ['pause']);
      code = "console.log('Paused.'); if (process.argv[1] === 'pause-error') process.exitCode = 2";
      if (!fault) worker.stdin.end('pause');
    } else {
      assert.equal(command, 'run');
      assert.equal(args[1], '--cpu-only');
      code = `
        console.log(process.argv[2] === 'chat' ? 'Running: fixed CPU tasks with chat storage enabled.' :
          'Running: fixed CPU tasks only. No GPU or telemetry transmission.');
        console.log('CPU task claimed: ntask_1');
        console.log('CPU task receipt: ntask_1 SUCCEEDED');
        process.stdin.once('data', chunk => {
          if (chunk.toString() === 'crash') process.exit(2);
          console.log('Paused by account; local worker stopped.');
          process.stdin.destroy();
        });`;
    }
    const child = spawn(process.execPath, ['-e', code, fault, args.includes('--chat-history') ? 'chat' : 'cpu'],
      { windowsHide: true, stdio: 'pipe' });
    children.push(child);
    if (command === 'run') worker = child;
    return child;
  }, fault === 'stuck' ? 1200 : 5000, 2500);
  const act = (action, payload) => driver.handoff(action, 'synthetic', payload);
  async function enroll() {
    assert.equal(await act('pair'), 'ABCDE-FGHJK');
    await assert.rejects(act('enable'), /incomplete/);
    const saved = act('paired');
    children[0].stdin.end('approve');
    await saved;
  }
  return { commands, children, act, enroll, dispose: driver.dispose };
}

test('pair is persisted before enable, pause waits for both exits, disconnect never invokes pause', async () => {
  const h = harness();
  try {
    await h.enroll();
    await h.act('without-consent');
    const first = await h.act('enable');
    await h.act('verify-task', { taskId: 'ntask_1' });
    const restart = await h.act('restart');
    assert.equal(restart.oldPid, first.pid);
    assert.notEqual(restart.newPid, first.pid);
    const paused = await h.act('pause');
    assert.equal(paused.oldPid, restart.newPid);
    assert.equal(h.children[3].exitCode, 0);
    assert.equal(h.children[3].killed, false);
    const resumed = await h.act('enable');
    const disconnected = await h.act('disconnect');
    assert.equal(disconnected.oldPid, resumed.pid);
    assert.equal(h.children.at(-1).killed, true);
    await h.act('enable');
    assert.deepEqual(h.commands, ['pair', 'run', 'run', 'run', 'pause', 'run', 'run']);
  } finally {
    await h.dispose();
  }
  assert.ok(h.children.every(c => c.exitCode !== null || c.signalCode !== null));
});

test('failed pairing never enables a worker', async () => {
  const h = harness('pair-error');
  await assert.rejects(h.enroll(), /persist/);
  await assert.rejects(h.act('enable'), /incomplete/);
  assert.deepEqual(h.commands, ['pair']);
  await assert.rejects(h.dispose(), /unexpectedly/);
});

for (const fault of ['pause-error', 'stuck']) {
  test('pause fails closed on ' + fault, async () => {
    const h = harness(fault);
    try {
      await h.enroll();
      await h.act('enable');
      await assert.rejects(h.act('pause'), fault === 'stuck' ? /timed out/ : /not acknowledged/);
      assert.equal(h.children[1].killed, false);
    } finally {
      await h.dispose();
    }
    assert.equal(h.children[1].killed, true);
  });
}

test('a crash cannot count as an intentional disconnect or successful cleanup', async () => {
  const h = harness();
  await h.enroll();
  await h.act('enable');
  const child = h.children.at(-1);
  child.stdin.end('crash');
  await once(child, 'close');
  await assert.rejects(h.act('disconnect'), /unexpectedly/);
  await assert.rejects(h.dispose(), /unexpectedly/);
});

test('the primary status must refer to this device and distinguish pause from offline', async () => {
  const account = (node_id, ...states) => ({call: async (method, path) => {
    assert.deepEqual([method, path], ['GET', '/api/chat/primary-device']);
    return {status: 200, headers: {'x-chat-primary-device': 'required'}, json: {node_id, status: states.shift()}};
  }});
  await primaryStatus(account('A', 'paused'), 'A', 'paused');
  await primaryStatus(account('A', 'available', 'offline'), 'A', 'offline');
  await assert.rejects(primaryStatus(account('B', 'paused'), 'A', 'paused'), /identity/);
  await assert.rejects(primaryStatus(account('A', 'offline'), 'A', 'paused'), /confirmed/);
  await assert.rejects(primaryStatus(account('A', 'paused'), 'A', 'offline'), /must not pause/);
});

test('receipt cannot match a partial ID or a failed task', () => {
  assert.deepEqual(parseNodeTaskLog(['CPU task claimed: ntask_10', 'CPU task receipt: ntask_1 RECONCILING'], 'ntask_1'),
    {claimed: false, receipt: false});
});

const primary = '/api/chat/primary-device';
const archive = '/api/chat/conversations';
const inference = '/api/model-inference';
const post = pathname => ({method: 'POST', pathname});
const append = post(archive + '/fixture/messages');

function twoTurns() {
  const unknown = {offset: 1, key: 'mi_' + 'a'.repeat(48)};
  const read = {method: 'GET', pathname: inference + '/' + unknown.key};
  const events = [post(archive), post(inference), {pathname: inference, status: 502}, read,
    {pathname: read.pathname, status: 200}, {method: 'GET', pathname: primary}];
  const boundary = events.length;
  events.push(post(inference + '/authorizations'), post(inference), {pathname: inference, status: 200});
  return {page: {events}, unknown, boundary, read};
}

test('continuous unknown and abandoned phases count separate submissions without discarding events', () => {
  const {page, unknown, boundary} = twoTurns();
  Object.freeze(page.events);
  assertUnknownOutcome(page, unknown.offset, unknown.key, boundary);
  assertAbandonedTurn(page, unknown, boundary);
  assert.equal(page.events.length, 9);
});

test('unknown phase rejects duplicate POST, wrong or extra receipt reads, and late archive writes', () => {
  const {page, unknown, boundary, read} = twoTurns();
  const wrong = {...read, pathname: inference + '/mi_' + 'b'.repeat(48)};
  const verify = events => assertAbandonedTurn({events}, unknown, events.length - (page.events.length - boundary));
  assert.throws(() => verify(page.events.map(event => event === read ? wrong : event)), /original operation/);
  assert.throws(() => verify(page.events.filter(event => event !== read)), /original operation/);
  for (const extra of [post(inference), read, wrong, append, {method: 'DELETE', pathname: archive + '/fixture'}]) {
    assert.throws(() => verify([...page.events.slice(0, boundary), extra, ...page.events.slice(boundary)]),
      /original operation|history mutation/);
  }
});

test('abandoned phase rejects missing or repeated POST, old or foreign receipt reads and writes through close', () => {
  const {page, unknown, boundary, read} = twoTurns();
  const verify = events => assertAbandonedTurn({events}, unknown, boundary);
  assert.throws(() => verify(page.events.slice(0, boundary)), /abandoned turn/);
  assert.throws(() => verify([...page.events, read, read]), /abandoned turn/);
  for (const extra of [post(inference), read, {...read, pathname: inference + '/mi_' + 'b'.repeat(48)}, post(archive), append]) {
    assert.throws(() => verify([...page.events.slice(0, boundary), extra, ...page.events.slice(boundary)]),
      /abandoned turn|history mutation/);
    assert.throws(() => verify([...page.events, extra]), /abandoned turn|history mutation/);
  }
});

// Render only the controls and request metadata used by the temporary-save driver.
function temporaryPage(fault) {
  const events = [post(inference), {pathname: inference, status: 200}];
  const clicks = [];
  let selected;
  let confirmations = 0;
  const element = innerText => ({
    innerText, getClientRects: () => [1], setAttribute() { selected = innerText; }, removeAttribute() {},
  });
  const document = {
    querySelector: selector => selector === '.av-primary-expand' ? element('') : null,
    querySelectorAll(selector) {
      switch (selector) {
        case '.av-primary-expand button': return [element('刷新主电脑')];
        case '.av-chat-status-strip [role=status]': return [element(fault === 'mode' ? '聊天存储可用' : '临时聊天（仅本页保留）')];
        case '.av-chat-transcript button':
          return fault === 'missing' ? [] : [element(clicks.length === 1 ? '保存本页对话到主电脑' : '确认保存')];
        case '.av-chat-transcript [role=status]': return [element('主电脑已保存')];
        default: throw Error('unexpected selector');
      }
    },
  };
  const page = {
    events, front: async () => {},
    evaluate(expression) {
      const ok = runInNewContext(expression, {document});
      assert.ok(ok, 'driver requested control outside temporary flow');
      return ok;
    },
    click(selector) {
      assert.equal(selector, '[data-path-b-click]');
      clicks.push(selected);
      if (selected === '刷新主电脑') {
        if (fault !== 'stale') events.push({pathname: primary, method: 'GET'});
        events.push({pathname: primary, status: 200});
      } else if (selected === '保存本页对话到主电脑') {
        if (fault === 'early') events.push(post(archive));
      } else if (selected === '确认保存') {
        events.push(post(archive), {pathname: archive, status: 201}, append, {pathname: append.pathname, status: 200});
      }
    },
  };
  const account = {async call(method, path) {
    assert.deepEqual([method, path], ['GET', primary]);
    const changed = ++confirmations === 2 && fault === 'rebound';
    return {status: 200, headers: {'x-chat-primary-device': 'required'},
      json: {node_id: changed ? 'B' : 'A', status: 'available'}};
  }};
  return {page, account, clicks};
}

test('temporary mode survives primary refresh and saves once only after confirmation', async () => {
  const {page, account, clicks} = temporaryPage();
  await recoverTemporary(page, account, 'A', 0);
  const receipt = await saveTemporary(page, 0);
  assert.equal(receipt.id, 'fixture');
  assert.deepEqual(clicks, ['刷新主电脑', '保存本页对话到主电脑', '确认保存']);
  const {read} = twoTurns();
  assert.throws(() => checkTemporarySave({events: [...page.events, read]}, 0, receipt.confirmation, receipt.id), /receipt/);
  page.events.push(post(inference));
  assert.throws(() => checkTemporarySave(page, 0, receipt.confirmation, receipt.id), /inference/);
});

test('temporary recovery rejects missing refresh GET, swapped device and unconfirmed writes', async () => {
  for (const [fault, reason] of [['stale', /missing GET/], ['rebound', /lost the available primary/],
    ['mode', /outside temporary flow/], ['missing', /outside temporary flow/]]) {
    const {page, account} = temporaryPage(fault);
    await assert.rejects(recoverTemporary(page, account, 'A', 0), reason);
  }
  const {page, account} = temporaryPage('early');
  await recoverTemporary(page, account, 'A', 0);
  await assert.rejects(saveTemporary(page, 0), /history mutation/);
});

test('temporary archive rejects early, missing, reordered, unrelated or duplicate writes', () => {
  const create = post(archive);
  for (const writes of [[create], [append], [append, create], [create, create, append], [create, append, append],
    [create, post(archive + '/other/messages')], [create, append, {method: 'DELETE', pathname: archive + '/fixture'}]]) {
    assert.throws(() => checkTemporarySave({events: [post(inference), ...writes]}, 0, 1, 'fixture'), /confirmed/);
  }
  assert.throws(() => checkTemporarySave({events: [post(inference), create, append]}, 0, 2, 'fixture'), /confirmed/);
});

const known = {id: 'original', title: 'known', abandoned: 'discard', retained: 'keep'};
const row = (id, title) => ({id, title, assistant: 'gpt'});
const original = row(known.id, known.title);
const retained = row('saved', known.retained);

// Execute the driver's actual DOM predicates against one synthetic snapshot per click.
function historyReader(pages, fault) {
  const location = {origin: 'https://127.0.0.3:57643', pathname: '/dashboard/chat/gpt'};
  const resources = [];
  const events = [];
  const clicks = [];
  let index = -1;
  let selected;
  const element = label => ({
    innerText: label, textContent: label, getClientRects: () => [1],
    setAttribute() { selected = label; }, removeAttribute() {},
  });
  const heading = element(fault === 'assistant' ? 'Gemini · 本机历史' : 'GPT · 本机历史');
  const refresh = {...element('刷新'), disabled: false};
  const more = element('加载更多会话');
  const controls = () => index + 1 < pages.length && index >= 0 ? [refresh, more] : [refresh];
  const list = {
    ...element(''),
    querySelectorAll: () => pages.slice(0, index + 1).flat().map(item => element(item.title)),
  };
  const drawer = {
    ...element(''),
    querySelector: selector => selector === 'strong' ? heading :
      selector === 'ul.av-history-list' && fault !== 'unloaded' ? list : null,
    querySelectorAll: controls,
  };
  const document = {
    querySelector: selector => selector === '#av-chat-history-drawer' && !(index >= 0 && fault === 'gone') ? drawer : null,
    querySelectorAll: selector => selector.endsWith(' strong') ? [heading] : controls(),
  };
  const performance = {now: () => 100 + index, getEntriesByType: () => resources};
  const page = {
    events,
    evaluate(expression) {
      const value = runInNewContext(expression, {document, location, performance, URL});
      // No further renders are possible in this fixture. Fail instead of waiting 35 seconds.
      if (value === false) throw Error('no matching drawer snapshot');
      return value;
    },
    click() {
      index++;
      clicks.push(selected);
      events.push({method: 'GET', pathname: archive}, {status: 200, pathname: archive});
      const limit = fault === 'sidebar' ? 5 : 20;
      const name = location.origin + archive + '?assistant=gpt&limit=' + limit + (index ? '&cursor=next' : '');
      resources.push({name, startTime: fault === 'old' ? 1 : performance.now(),
        responseStatus: fault === 'failed' ? 503 : 200, initiatorType: 'fetch'});
      refresh.disabled = fault === 'busy';
    },
  };
  const account = {async call(method, path, headers) {
    assert.equal(method, 'GET');
    assert.equal(headers['X-Chat-Primary-Device'], 'A');
    assert.equal(path, archive + '?assistant=gpt&limit=20' + (index ? '&cursor=next' : ''));
    const items = fault === 'stale' ? [...pages[index], retained] : pages[index];
    return {status: 200, json: {items, next_cursor: index + 1 < pages.length ? 'next' : null}};
  }};
  return {verify: id => verifyTemporaryHistory(page, account, 'A', known, id), clicks};
}

test('fresh GPT drawer checks exact titles on all pages before and after manual save', async () => {
  const before = historyReader([[row('similar', 'keep-more')], [original]]);
  await before.verify();
  assert.deepEqual(before.clicks, ['刷新', '加载更多会话']);
  const after = historyReader([[retained], [original]]);
  await after.verify(retained.id);
  assert.deepEqual(after.clicks, ['刷新', '加载更多会话']);
});

test('drawer verification rejects unmounted, unloaded, busy, wrong-assistant and stale snapshots', async () => {
  for (const fault of ['gone', 'unloaded', 'busy', 'assistant', 'old', 'sidebar', 'failed', 'stale']) {
    await assert.rejects(historyReader([[original]], fault).verify(), /no matching drawer snapshot/);
  }
});

test('drawer rejects missing known history, premature or abandoned saves, and absent or duplicate retained titles', async () => {
  const discarded = row('other', known.abandoned);
  await assert.rejects(historyReader([[retained]]).verify(retained.id), /known history/);
  await assert.rejects(historyReader([[original], [retained]]).verify(), /retained temporary/);
  await assert.rejects(historyReader([[original], [discarded]]).verify(), /abandoned temporary/);
  await assert.rejects(historyReader([[original, retained], [discarded]]).verify(retained.id), /abandoned temporary/);
  await assert.rejects(historyReader([[original]]).verify(retained.id), /retained temporary/);
  await assert.rejects(historyReader([[original, retained], [row('duplicate', known.retained)]]).verify(retained.id),
    /retained temporary/);
  await assert.rejects(historyReader([[original, retained]]).verify('wrong'), /retained temporary/);
});

const assistants = [['gpt', 'GPT'], ['gemini', 'Gemini']];

// Run the real markControl and navigation predicates on a static synthetic page.
function assistantPage(cards, {sidebar = true, wrongRoute = false, composer = true} = {}) {
  const location = {pathname: ''};
  const actions = [];
  let selected;
  const links = (area, items) => items.map(([id, innerText, hidden]) => ({
    area, innerText, href: '/dashboard/chat/' + id,
    getClientRects: () => hidden ? [] : [1],
    setAttribute() { selected = this; }, removeAttribute() { selected = undefined; },
  }));
  const anchors = [...links('sidebar', sidebar ? assistants : []), ...links('grid', cards)];
  const document = {
    querySelectorAll(selector) {
      return anchors.filter(link => {
        const target = 'a[href="' + link.href + '"]';
        return selector === target || (link.area === 'grid' && selector === '.av-assistant-grid ' + target);
      });
    },
    querySelector(selector) {
      if (selector === '[data-path-b-click]') return selected;
      return selector === '#av-chat-prompt' && composer && selected ? {} : null;
    },
  };
  return {
    actions,
    front() { actions.push('front'); },
    goto(path) { actions.push(path); location.pathname = path; },
    evaluate(expression) {
      const result = runInNewContext(expression, {document, location});
      // No new render is possible here. Avoid waiting for the browser timeout.
      if (result === false) throw Error(selected ? 'navigation incomplete' : 'no unique visible target');
      return result;
    },
    click(selector) {
      assert.equal(selector, '[data-path-b-click]');
      actions.push(selected.area + selected.href);
      if (!wrongRoute) location.pathname = selected.href;
    },
  };
}

test('desktop assistant links are ambiguous globally but only the matching grid card is clicked', async () => {
  for (const [id, label] of assistants) {
    const page = assistantPage(assistants);
    const globalLink = 'a[href="/dashboard/chat/' + id + '"]';
    assert.equal(page.evaluate('document.querySelectorAll(' + JSON.stringify(globalLink) + ').length'), 2);
    await assert.rejects(clickText(page, label, globalLink), /no unique visible target/);
    await assistant(page, id, label);
    assert.deepEqual(page.actions, ['front', '/dashboard/chat', 'grid/dashboard/chat/' + id]);
  }
});

test('mobile assistant navigation works without sidebar links', async () => {
  for (const [id, label] of assistants) {
    const page = assistantPage(assistants, {sidebar: false});
    await assistant(page, id, label);
    assert.deepEqual(page.actions, ['front', '/dashboard/chat', 'grid/dashboard/chat/' + id]);
  }
});

test('assistant navigation rejects sidebar-only, duplicate, hidden, mislabeled or misrouted cards', async () => {
  for (const [id, label] of assistants) {
    for (const cards of [[], [[id, label], [id, label]], [[id, label, true]], [[id, label + ' extra']], [['other', label]]]) {
      const page = assistantPage(cards);
      await assert.rejects(assistant(page, id, label), /no unique visible target/);
      assert.deepEqual(page.actions, ['front', '/dashboard/chat']);
    }
  }
});

test('assistant click requires both the destination route and its composer', async () => {
  for (const fault of [{wrongRoute: true}, {composer: false}]) {
    const page = assistantPage(assistants, fault);
    await assert.rejects(assistant(page, 'gpt', 'GPT'), /navigation incomplete/);
    assert.deepEqual(page.actions, ['front', '/dashboard/chat', 'grid/dashboard/chat/gpt']);
  }
});
