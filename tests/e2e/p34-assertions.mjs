import { isDeepStrictEqual } from 'node:util';
import { check, expect, token } from './common.mjs';

export const assistants = ['gpt', 'gemini', 'claude', 'general'];
export const primary = '/api/chat/primary-device';
export const conversations = '/api/chat/conversations';
export const poll = '/api/node/chat/poll';
export const result = '/api/node/chat/result';
export const chatCapability = 'chat-history-v1';
export const gpuCapability = 'livetalking-cuda-v1';
export const scope = /^[a-zA-Z0-9_-]{1,128}$/;
const accountPattern = /^cha_[a-f0-9]{64}$/;
const columns = {
  list: ['limit', 'cursor'], get: ['conversation_id', 'limit', 'cursor'],
  create: ['operation_id', 'title'], append: ['conversation_id', 'operation_id', 'expected_version', 'messages'],
  rename: ['conversation_id', 'operation_id', 'expected_version', 'title'],
  delete: ['conversation_id', 'operation_id', 'expected_version'],
};

export function privateResponse(response, status, label, code) {
  check(/(?:^|,|\s)no-store(?:,|$)/i.test(response.headers['cache-control'] ?? ''), label + ' cache policy');
  return expect(response, status, label, code);
}

export function noAccountFields(value) {
  const entries = value && typeof value === 'object' ? Object.entries(value) : [];
  check(entries.every(([key]) => !['account_id', 'chat_primary'].includes(key)), 'account markers leaked outside eligible heartbeat or command');
  for (const [, child] of entries) noAccountFields(child);
}

export function heartbeatFields(value, nodeID, isPrimary, previous) {
  check(value?.node_id === nodeID && value.status === 'online' && accountPattern.test(value.account_id ?? '') &&
    value.chat_primary === isPrimary && (previous === undefined || value.account_id === previous),
  'heartbeat device, authenticated account or primary flag mismatch');
  return value.account_id;
}

export function commandFields(value, account, assistant, operation, input, now = Date.now()) {
  check(value && columns[operation] && assistants.includes(assistant) && accountPattern.test(account) &&
    value.account_id === account && value.assistant === assistant && value.operation === operation &&
    /^chreq_[a-f0-9]{48}$/.test(value.request_id ?? '') && Date.parse(value.expires_at) > now,
  'claimed operation has incorrect scope, kind, identifier or deadline');
  const base = ['request_id', 'account_id', 'assistant', 'operation', 'expires_at'];
  check(Object.keys(value).every(key => base.includes(key) || columns[operation].includes(key)) &&
    columns[operation].every(key => isDeepStrictEqual(value[key], input[key])),
  'claimed operation fields differ from the browser request');
}

// Go time.Time emits RFC3339Nano without trailing fractional zeros. Parse the
// calendar and the fraction separately so that no nanoseconds are discarded.
function instant(value, field) {
  const match = typeof value === 'string' &&
    /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d):(\d\d)(?:\.(\d{1,9}))?(Z|([+-])(\d\d):(\d\d))$/i.exec(value);
  check(match, field + ' invalid timestamp type=' + typeof value);
  const [, year, month, day, hour, minute, second, fraction = '', , sign, oh = '00', om = '00'] = match;
  const date = new Date(0);
  date.setUTCFullYear(+year, +month - 1, +day);
  check(date.getUTCFullYear() === +year && date.getUTCMonth() === +month - 1 && date.getUTCDate() === +day &&
    +hour < 24 && +minute < 60 && +second < 60 && +oh < 24 && +om < 60, field + ' invalid calendar or offset');
  const offset = (sign === '-' ? -1 : 1) * (+oh * 60 + +om);
  const seconds = date.getTime() / 1000 + (+hour * 60 + +minute - offset) * 60 + +second;
  return {ns: BigInt(seconds) * 1000000000n + BigInt(fraction.padEnd(9, '0')), precision: fraction.length};
}

const summaryKeys = ['id', 'assistant', 'title', 'version', 'created_at', 'updated_at'];

function checkShape(row, label) {
  check(row && typeof row === 'object' && !Array.isArray(row), label + ' summary type=' + typeof row);
  for (const key of summaryKeys) {
    check(Object.hasOwn(row, key), label + ' missing ' + key);
    check(typeof row[key] === (key === 'version' ? 'number' : 'string'), label + ' ' + key + ' type=' + typeof row[key]);
  }
  check(Object.keys(row).length === summaryKeys.length, label + ' unexpected field');
}

export function deviceReplay(saved, replay) {
  checkShape(saved, 'saved');
  checkShape(replay, 'replay');
  const changed = summaryKeys.filter(key => saved[key] !== replay[key]);
  const versions = changed.includes('version') ? ' versions=' + saved.version + '/' + replay.version : '';
  check(isDeepStrictEqual(saved, replay), 'device replay changed fields=' + changed.join(',') + versions);
}

export function coreReplay(device, core, id, title) {
  checkShape(device, 'device');
  checkShape(core, 'Core');
  check(scope.test(device.id), 'invalid device summary id');
  for (const [key, expected] of Object.entries({id, title, assistant: 'gpt', version: 3})) {
    const versions = key === 'version' ? ' versions=' + device.version + '/' + core.version : '';
    check(device[key] === expected && core[key] === expected, 'rename mismatch ' + key + versions);
  }
  let created;
  for (const key of ['created_at', 'updated_at']) {
    const a = instant(device[key], key);
    const b = instant(core[key], key);
    const diagnostic = key + ' precision=' + a.precision + '/' + b.precision + ' delta_ns=' + (b.ns - a.ns);
    check(a.ns === b.ns, diagnostic);
    if (device[key] !== core[key]) console.log('INFO rename replay ' + diagnostic);
    if (key === 'created_at') created = a.ns;
    else check(a.ns >= created, 'updated_at precedes created_at');
  }
}

export function summaryFields(value, assistant, version, title, id) {
  check(value && scope.test(value.id ?? '') && value.assistant === assistant && value.version === version &&
    value.title === title && (id === undefined || value.id === id) && Number.isFinite(Date.parse(value.created_at)) &&
    Date.parse(value.updated_at) >= Date.parse(value.created_at),
  'acknowledged conversation scope, version, title or timestamps differ');
  return value;
}

const recentKeys = new Set(['kind', 'id', 'title', 'app_id', 'status', 'release', 'created_at', 'updated_at',
  'started_at', 'stopped_at', 'released_at']);
const releases = new Set(['not_claimed', 'pending', 'unconfirmed', 'confirmed']);
const recentStatuses = {
  run: ['PENDING', 'PREPARING', 'RUNNING', 'STOPPING', 'STOPPED', 'SUCCEEDED', 'FAILED', 'RECONCILING'],
  device_session: ['PENDING', 'STARTING', 'READY', 'STOPPED', 'FAILED', 'INTERRUPTED'],
};
export function recentPage(value, canaries) {
  check(Object.keys(value ?? {}).every(key => ['items', 'next_cursor'].includes(key)) &&
    Array.isArray(value?.items) && (value.next_cursor === null || typeof value.next_cursor === 'string'),
  'recent response pagination or top-level fields differ from contract');
  const ids = new Set();
  for (const item of value.items) {
    check(item && Object.keys(item).every(key => recentKeys.has(key)) &&
      Object.values(item).every(field => typeof field === 'string') &&
      Object.hasOwn(recentStatuses, item.kind) && recentStatuses[item.kind].includes(item.status) &&
      ['id', 'title', 'app_id'].every(key => typeof item[key] === 'string' && item[key].length) &&
      !ids.has(item.id) && Number.isFinite(Date.parse(item.created_at)) && Number.isFinite(Date.parse(item.updated_at)) &&
      !canaries.some(marker => Object.values(item).some(field => field.includes(marker))),
    'recent contains a duplicate, an unexpected shape or a private canary');
    ids.add(item.id);
    if (item.kind === 'device_session') {
      check(/^aps_[a-f0-9]{32}$/.test(item.id) && item.app_id === 'livetalking' && releases.has(item.release) &&
        (item.release === 'confirmed' ? Number.isFinite(Date.parse(item.released_at)) : !('released_at' in item)),
      'recent device summary has invalid scope or release evidence');
    } else {
      check(!['release', 'released_at', 'started_at', 'stopped_at'].some(key => key in item), 'ordinary run contains media lifecycle fields');
    }
  }
  return value.items;
}

// One memory store per simulated device. Snapshots and replay records are copied
// so later operations cannot change a captured result. This fixture has no I/O.
export function memoryNode() {
  const partitions = new Map();
  return cmd => {
    const namespace = cmd.account_id + '/' + cmd.assistant;
    if (!partitions.has(namespace)) partitions.set(namespace, { items: new Map(), receipts: new Map() });
    const { items, receipts } = partitions.get(namespace);
    const fail = code => ({ error: { code } });
    const answer = value => ({ result: structuredClone(value) });
    const fields = Object.fromEntries(columns[cmd.operation].map(key => [key, cmd[key]]));
    const previous = receipts.get(cmd.operation_id);
    if (previous) {
      return previous.kind === cmd.operation && isDeepStrictEqual(previous.fields, fields)
        ? answer(previous.value) : fail('operation_conflict');
    }
    const row = items.get(cmd.conversation_id);
    if (cmd.operation === 'list') {
      return answer({ items: [...items.values()].map(item => item.summary).reverse().slice(0, cmd.limit), next_cursor: null });
    }
    if (cmd.operation === 'get') {
      return row ? answer({ ...row.summary, messages: row.messages.slice(0, cmd.limit), next_cursor: null }) : fail('not_found');
    }
    const stamp = new Date().toISOString();
    let value;
    if (cmd.operation === 'create') {
      value = { id: 'c_' + token(), assistant: cmd.assistant, title: cmd.title ?? 'Synthetic conversation',
        version: 1, created_at: stamp, updated_at: stamp };
      items.set(value.id, { summary: value, messages: [] });
    } else {
      if (!row) return fail('not_found');
      if (cmd.expected_version !== row.summary.version) return fail('version_conflict');
      if (cmd.operation === 'delete') {
        items.delete(cmd.conversation_id);
        value = {};
      } else {
        if (cmd.operation === 'append') {
          row.messages.push(...cmd.messages.map(message => ({ ...message, id: 'm_' + token(), created_at: stamp })));
        }
        value = { ...row.summary, title: cmd.title ?? row.summary.title, version: row.summary.version + 1, updated_at: stamp };
        row.summary = value;
      }
    }
    receipts.set(cmd.operation_id, { kind: cmd.operation, fields: structuredClone(fields), value: structuredClone(value) });
    return answer(value);
  };
}
