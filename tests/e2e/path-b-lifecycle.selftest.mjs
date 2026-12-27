import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import test from 'node:test';
import { nativeLifecycle, parseNodeTaskLog, primaryStatus } from './path-b-browser.mjs';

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
