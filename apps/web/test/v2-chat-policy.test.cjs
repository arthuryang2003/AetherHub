const assert = require('node:assert/strict');
const {test} = require('node:test');
const {
  allChatModelChoices, assistantForChoice, assistantModels, authorizationBindingKey, autoChatTitle, CHAT_HISTORY_MESSAGE_MAX_BYTES,
  CHAT_MESSAGE_MAX_BYTES, CHAT_TOTAL_MAX_BYTES, chatBytes, chatModelChoices, contextFor,
  eligiblePrimary, platformModelAssistant, readPrimary, readConversationList, readConversationPage, validChatMessage, validTitle,
} = require('../app/v2-chat-policy.ts');
const {resolveAuthMode} = require('../app/auth-mode.ts');
const {readEmailSession} = require('../app/cookie-session.ts');
const {
  coreContextInputAllowance, estimateChargeMinor, formatDisplayPoints, formatMinorPoints, formatMinorRate,
  isUnknownInferenceStatus, minimumPlatformChargeMinor, MODEL_CHAT_MESSAGE_MAX_BYTES, MODEL_CHAT_TOTAL_MAX_BYTES,
  MODEL_INFERENCE_TIMEOUT_MS, modelPresetBases, readModelAuthorization, readModelDispatch, readModelInference,
  readPlatformCatalog, recommendedPlatformChargeMinor, validModelAuthorization, validModelInference,
} = require('../app/model-service-policy.ts');

const pair = (content = '问', answer = '答') => [{role: 'user', content}, {role: 'assistant', content: answer}];

test('context sends the latest complete pairs and draft up to nine turns', () => {
  const history = Array.from({length: 8}, (_, i) => pair('question ' + i, 'answer ' + i)).flat();
  const context = contextFor(history, 'follow-up');
  assert.deepEqual(context.messages, [...history.slice(-8), {role: 'user', content: 'follow-up'}]);
  assert.equal(context.omitted, 8);
  assert.equal(history.length, 16);
});

test('context enforces 24 KiB per-turn / 60 KiB total UTF-8 limits and unifies 24 KiB history limit (inclusive)', () => {
  assert.equal(CHAT_MESSAGE_MAX_BYTES, 24 * 1024);
  assert.equal(CHAT_TOTAL_MAX_BYTES, 60 * 1024);
  assert.equal(MODEL_CHAT_MESSAGE_MAX_BYTES, 24 * 1024);
  assert.equal(MODEL_CHAT_TOTAL_MAX_BYTES, 60 * 1024);
  assert.equal(CHAT_HISTORY_MESSAGE_MAX_BYTES, 24 * 1024);

  // 18 KiB Chinese reply (6,000 Chinese chars = 18,000 UTF-8 bytes, between 16 KiB and 24 KiB)
  const reply18k = '中文长回复'.repeat(1200);
  assert.equal(chatBytes(reply18k), 18000);
  assert.ok(chatBytes(reply18k) > 16384 && chatBytes(reply18k) <= 24576);
  assert.equal(validChatMessage(reply18k), true);

  // 3-turn conversation carrying 18 KiB Chinese assistant replies
  const history3 = [
    ...pair('第一轮提问', reply18k),
    ...pair('第二轮追问', reply18k + '补充说明'),
  ];
  const ctx3 = contextFor(history3, '第三轮继续追问');
  assert.ok(ctx3);
  assert.equal(ctx3.omitted, 0);
  assert.equal(ctx3.messages.length, 5);
  assert.deepEqual(ctx3.messages, [
    {role: 'user', content: '第一轮提问'},
    {role: 'assistant', content: reply18k},
    {role: 'user', content: '第二轮追问'},
    {role: 'assistant', content: reply18k + '补充说明'},
    {role: 'user', content: '第三轮继续追问'},
  ]);
  const ref = {scope: 'personal', service_id: `ms_${'a'.repeat(48)}`, model_id: `mm_${'b'.repeat(48)}`, revision: 2};
  assert.equal(validModelInference({
    purpose: 'chat', model_service: ref, consent: true,
    idempotency_key: `mi_${'0'.repeat(12)}${'e'.repeat(36)}`,
    messages: ctx3.messages,
  }), true);

  // Boundary: exact 24 KiB (24,576 UTF-8 bytes inclusive) accepted; 24,577 rejected
  const exact24k = '数'.repeat(8192);
  assert.equal(chatBytes(exact24k), 24576);
  assert.equal(validChatMessage(exact24k), true);
  assert.equal(validChatMessage(exact24k + 'a'), false);
  assert.equal(contextFor([], exact24k + 'a'), null);
  assert.equal(contextFor([], 'a\0b'), null);
  const reply21k = '字'.repeat(7000); // 21,000 bytes; 3 pairs = 63,000 bytes > 60 KiB (61,440)
  assert.equal(validChatMessage(reply21k), true);
  const over60k = contextFor([
    ...pair('旧问1', reply21k),
    ...pair('旧问2', reply21k),
    ...pair('新问3', reply21k),
  ], '最新追问');
  assert.equal(over60k.messages.length, 5);
  assert.equal(over60k.messages[0].content, '旧问2');
  assert.equal(over60k.messages[2].content, '新问3');
  assert.equal(over60k.messages[4].content, '最新追问');
  assert.equal(over60k.omitted, 2);
  assert.deepEqual(contextFor([...pair(), ...pair('x', 'x'.repeat(24577))], '跟进').messages,
    [{role: 'user', content: '跟进'}]);
  assert.deepEqual(contextFor([pair()[1]], '跟进').messages, [{role: 'user', content: '跟进'}]);
});

test('dynamic context budget matches Core model_billing_store.go and distinguishes 502 vs 409 error semantics', () => {
  const pricing = {price_version: 1, unit: 'point_minor', input_minor_per_1k: 100, output_minor_per_1k: 300};
  const reply18k = '长'.repeat(6000); // 18,000 UTF-8 bytes
  const msgs = [{role: 'user', content: '问'}, {role: 'assistant', content: reply18k}, {role: 'user', content: '续问'}];
  const expectedAllowance = 64 + (chatBytes('问') + 16) + (18000 + 16) + (chatBytes('续问') + 16);
  assert.equal(coreContextInputAllowance(msgs), expectedAllowance);
  assert.equal(minimumPlatformChargeMinor(pricing, msgs), estimateChargeMinor(pricing, expectedAllowance, 1));
  assert.ok(minimumPlatformChargeMinor(pricing, msgs) > 1800, '18 KiB context requires >18.00 points under 1.00/1K input');
  assert.equal(recommendedPlatformChargeMinor(pricing, msgs, {daily_budget_minor: 5000}), Math.min(5000, estimateChargeMinor(pricing, expectedAllowance, 1024)));

  // 502 model_connection_failed is a confirmed pre-execution rejection (released), NOT unknown
  assert.equal(isUnknownInferenceStatus(502, 'model_connection_failed'), false);
  // 502 model_inference_outcome_unknown IS unknown
  assert.equal(isUnknownInferenceStatus(502, 'model_inference_outcome_unknown'), true);
  // 409 idempotency_conflict and model_dispatch_used MUST query original key read-only
  assert.equal(isUnknownInferenceStatus(409, 'idempotency_conflict'), true);
  assert.equal(isUnknownInferenceStatus(409, 'model_dispatch_used'), true);
  // 409 model_budget_too_low and insufficient_balance are definite pre-dispatch rejections
  assert.equal(isUnknownInferenceStatus(409, 'model_budget_too_low'), false);
  assert.equal(isUnknownInferenceStatus(409, 'insufficient_balance'), false);
});

test('inference timeout covers Core 95s upstream + forwarding margin', () => {
  assert.ok(MODEL_INFERENCE_TIMEOUT_MS >= 105000, 'inference timeout must exceed Core 95s upstream and 105s receipt window');
});

test('readEmailSession preserves precision while remaining compatible with integer-only responses', () => {
  const base = {
    tenant_id: 'tenant_1', display_name: '测试', balance_points: 29, available_points: 29,
    unit: 'points', demo: false, expires_at: '2027-01-02T00:00:00Z',
  };
  const withPrecision = readEmailSession({
    ...base,
    precision: {unit: 'point_minor', scale: 100, balance_minor: 2965, available_minor: 2965, held_minor: 0},
  });
  assert.deepEqual(withPrecision.precision, {unit: 'point_minor', scale: 100, balance_minor: 2965, available_minor: 2965, held_minor: 0});
  assert.equal(formatDisplayPoints(withPrecision.available_points, withPrecision.precision.available_minor), '29.65 积分');
  const legacyOnly = readEmailSession(base);
  assert.equal(legacyOnly.precision, undefined);
  assert.equal(formatDisplayPoints(legacyOnly.available_points, legacyOnly.precision?.available_minor), '29 点');
  const combined = allChatModelChoices(
    {available: true, transport_available: true, inference_available: true, platform_manage_available: false, items: []},
    {available: false, items: []},
  );
  assert.deepEqual(combined, {personal: [], platform: []});
});

test('primary selection requires the declared online Windows amd64 capability, independent of GPU', () => {
  const candidate = {platform: 'windows', arch: 'amd64', status: 'ONLINE', capabilities: ['chat-history-v1']};
  assert.equal(eligiblePrimary(candidate), true);
  assert.equal(eligiblePrimary({...candidate, platform: 'linux'}), false);
  assert.equal(eligiblePrimary({...candidate, status: 'paused'}), false);
  assert.equal(eligiblePrimary({...candidate, capabilities: ['livetalking-cuda-v1']}), false);
  assert.deepEqual(readPrimary({status: 'unbound', node_id: null}, true), {status: 'unbound', node_id: null, guarded: true});
  assert.throws(() => readPrimary({status: 'available', node_id: null}, true));
});

test('model listing requires HopsAPI, account configuration, service, model and inference availability', () => {
  const model = (model, enabled = true) => ({id: model + '_id', name: model, model, enabled});
  const service = {id: 'example', provider_kind: 'hops', base_url: 'https://hopsapi.com/v1', credential_configured: true,
    scope: 'personal', enabled: true, revision: 1, models: [model('openai/gpt-4o'), model('google/gemini-2.5'),
      model('anthropic/claude-3'), model('other'), model('gpt-4', false)]};
  const list = {available: true, inference_available: true, items: [service, {...service, provider_kind: 'openai'},
    {...service, credential_configured: false}, {...service, base_url: 'https://example.test/v1'}]};
  assert.deepEqual(['gpt','gemini','claude','general'].map(id => assistantModels(list,id).map(entry => entry.model.model)),
    [['openai/gpt-4o'], ['google/gemini-2.5'], ['anthropic/claude-3'], ['other']]);
  assert.deepEqual(assistantModels({...list, inference_available: false}, 'gpt'), []);
});

test('archive responses stay scoped to the current assistant and obey byte and cursor constraints', () => {
  const at = '2026-12-26T00:00:00.000Z';
  const summary = {id: 'c_abc', assistant: 'gpt', title: '问候', version: 2, created_at: at, updated_at: at};
  const messages = [{id: 'm_a', role: 'user', content: '你好', created_at: at}];
  assert.equal(readConversationPage({...summary, messages, next_cursor: null}, 'gpt', summary.id).messages[0].content, '你好');
  assert.throws(() => readConversationPage({...summary, messages, next_cursor: null}, 'gpt', 'c_other'));
  assert.throws(() => readConversationList({items: [summary], next_cursor: null}, 'gemini'));
  assert.throws(() => readConversationList({items: [summary], next_cursor: 'cursor='}, 'gpt'));
  assert.equal(validTitle('字'.repeat(80)), true);
  assert.equal(validTitle('字'.repeat(81)), false);
  assert.equal(validChatMessage('字'.repeat(8192)), true);
  assert.equal(validChatMessage('字'.repeat(8193)), false);
  assert.equal(autoChatTitle(' 第一条\n消息 '), '第一条 消息');
  assert.equal(validTitle(autoChatTitle('🚀'.repeat(300))), true);
});

test('2.0 build defaults to email-cookie while remaining compatible with explicit legacy modes', () => {
  assert.equal(resolveAuthMode({}), 'email-cookie');
  assert.equal(resolveAuthMode({NEXT_PUBLIC_AUTH_MODE: 'email-cookie'}), 'email-cookie');
  assert.equal(resolveAuthMode({NEXT_PUBLIC_AUTH_MODE: 'cookie'}), 'cookie');
  assert.equal(resolveAuthMode({NEXT_PUBLIC_PUBLIC_BEARER: '1'}), 'public-bearer');
  assert.equal(resolveAuthMode({NEXT_PUBLIC_AUTH_MODE: 'public-bearer'}), 'public-bearer');
});

test('personal OpenAI, Gemini native, HopsAPI and platform catalog group cleanly with strict endpoint and pricing validation', () => {
  const sid = ch => `ms_${ch.repeat(48)}`;
  const mid = ch => `mm_${ch.repeat(48)}`;
  const personal = {
    available: true,
    transport_available: true,
    inference_available: true,
    platform_manage_available: false,
    items: [
      {id: sid('a'), name: '我的 OpenAI', provider_kind: 'openai', base_url: modelPresetBases.openai, scope: 'personal', credential_configured: true, enabled: true, revision: 2,
        models: [{id: mid('1'), name: 'GPT-4o', model: 'gpt-4o', enabled: true}]},
      {id: sid('b'), name: '我的 Gemini', provider_kind: 'gemini', base_url: modelPresetBases.gemini, scope: 'personal', credential_configured: true, enabled: true, revision: 1,
        models: [{id: mid('2'), name: 'Gemini 2.5', model: 'gemini-2.5-pro', enabled: true}]},
      {id: sid('c'), name: '错配地址', provider_kind: 'gemini', base_url: modelPresetBases.openai, scope: 'personal', credential_configured: true, enabled: true, revision: 1,
        models: [{id: mid('3'), name: 'Bad Gemini', model: 'gemini-2.5-flash', enabled: true}]},
    ],
  };
  const platformRaw = {
    available: true,
    items: [
      {scope: 'platform', service_id: sid('d'), model_id: mid('4'), revision: 3, provider_kind: 'openai', name: '平台 GPT',
        pricing: {price_version: 1, unit: 'point_minor', input_minor_per_1k: 100, output_minor_per_1k: 300},
        quota: {daily_request_limit: 20, daily_budget_minor: 2000}},
      {scope: 'platform', service_id: sid('e'), model_id: mid('5'), revision: 1, provider_kind: 'gemini', name: '平台 Gemini 2.5 Flash-Lite',
        pricing: {price_version: 2, unit: 'point_minor', input_minor_per_1k: 50, output_minor_per_1k: 150}},
      {scope: 'platform', service_id: sid('f'), model_id: mid('6'), revision: 1, provider_kind: 'hops', name: '平台旗舰 GPT-alias',
        pricing: {price_version: 1, unit: 'point_minor', input_minor_per_1k: 80, output_minor_per_1k: 240}},
    ],
  };
  const platform = readPlatformCatalog(platformRaw);
  const gptChoices = chatModelChoices(personal, platform, 'gpt');
  const geminiChoices = chatModelChoices(personal, platform, 'gemini');
  const generalChoices = chatModelChoices(personal, platform, 'general');
  assert.equal(gptChoices.personal.length, 1);
  assert.equal(gptChoices.platform.length, 1);
  assert.equal(geminiChoices.personal.length, 1);
  assert.equal(geminiChoices.personal[0].modelName, 'Gemini 2.5');
  assert.equal(geminiChoices.platform.length, 1);
  // Platform Hops model must NOT be alias-guessed into GPT even if display name contains "GPT"; it routes to general.
  assert.equal(platformModelAssistant('hops'), 'general');
  assert.equal(generalChoices.platform.length, 1);
  assert.equal(generalChoices.platform[0].name, '平台旗舰 GPT-alias');
  assert.equal(assistantForChoice(generalChoices.platform[0]), 'general');
  assert.equal('model' in platform.items[0], false);
  assert.equal(formatMinorRate(100), '1.00 积分/1K');
  assert.equal(estimateChargeMinor(platform.items[0].pricing, 2000, 1000), 500);
  assert.equal(estimateChargeMinor(platform.items[0].pricing, 1, 0), 1);
  assert.equal(estimateChargeMinor(platform.items[0].pricing, 0, 0), 0);
  assert.throws(() => readPlatformCatalog({available: true, items: [{...platformRaw.items[0], pricing: undefined}]}));

  const baseKey = authorizationBindingKey({actor: 'tenant_a', conversationId: 'chat_1', choice: gptChoices.platform[0], maxChargeMinor: 600});
  assert.notEqual(baseKey, authorizationBindingKey({actor: 'tenant_b', conversationId: 'chat_1', choice: gptChoices.platform[0], maxChargeMinor: 600}));
  assert.notEqual(baseKey, authorizationBindingKey({actor: 'tenant_a', conversationId: 'chat_2', choice: gptChoices.platform[0], maxChargeMinor: 600}));
  assert.notEqual(baseKey, authorizationBindingKey({actor: 'tenant_a', conversationId: 'chat_1', choice: {...gptChoices.platform[0], pricing: {...gptChoices.platform[0].pricing, price_version: 2}}, maxChargeMinor: 600}));
});

test('platform authorization, inference billing receipt and fixed-point wallet formatting follow 2.0 contract', () => {
  const ref = {scope: 'platform', service_id: `ms_${'a'.repeat(48)}`, model_id: `mm_${'b'.repeat(48)}`, revision: 3};
  const authId = `ma_${'c'.repeat(48)}`;
  const key = `mi_${'0'.repeat(12)}${'d'.repeat(36)}`;
  assert.equal(validModelAuthorization({conversation_id: 'chat-1', model_service: ref, consent: true, price_version: 1, max_charge_minor: 600}), true);
  assert.equal(validModelAuthorization({conversation_id: 'chat-1', model_service: ref, consent: true, max_charge_minor: 600}), false);
  assert.deepEqual(readModelAuthorization({id: authId, expires_at: '2027-01-02T01:00:00Z'}), {id: authId, expires_at: '2027-01-02T01:00:00Z'});
  assert.equal(validModelInference({
    purpose: 'chat', conversation_id: 'chat-1', model_service: ref, consent: true,
    authorization: {id: authId, price_version: 1, max_charge_minor: 600}, idempotency_key: key,
    messages: [{role: 'user', content: '你好'}],
  }), true);
  assert.equal(validModelInference({
    purpose: 'chat', model_service: ref, consent: true, idempotency_key: key,
    messages: [{role: 'user', content: '缺少授权'}],
  }), false);

  const settled = readModelInference({
    text: '你好！',
    usage: {input_tokens: 2000, output_tokens: 1000, total_tokens: 3000, source: 'provider_reported'},
    billing: {scope: 'platform', status: 'settled', unit: 'point_minor', price_version: 1, held_minor: 0, charged_minor: 500},
  });
  assert.equal(settled.billing.charged_minor, 500);
  const pendingReview = readModelDispatch({
    status: 'unknown',
    billing: {scope: 'platform', status: 'pending_review', unit: 'point_minor', price_version: 1, held_minor: 600, charged_minor: null},
  });
  assert.equal(pendingReview.billing.status, 'pending_review');
  assert.equal(pendingReview.billing.held_minor, 600);
  assert.equal(formatMinorPoints(2965), '29.65 积分');
  assert.equal(formatDisplayPoints(29, 2965), '29.65 积分');
  assert.equal(formatDisplayPoints(30, undefined), '30 点');
});
