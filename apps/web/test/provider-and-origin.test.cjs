const assert=require('node:assert/strict');
const {test}=require('node:test');
const {modelOptions,isModelMode}=require('../app/model-providers.ts');

const {studioPolicy}=require('../app/studio-origin.ts');
const {memorySession}=require('../app/browser-session.ts');
const {canStopGpu,gpuEvidenceTimings,gpuStatusLabels,verifiedGpuResult}=require('../app/gpu-evidence.ts');
const {canStartLiveTrial,liveTrialRequest}=require('../app/live-trial-policy.ts');
const {validateTrialIce}=require('../app/live-trial-ice.ts');
const {decodeLiveRecord,mediaBytes,mediaLimits,ndjsonFramer,pcmSamples,resetDecision,terminalLiveState,validateLiveJPEG}=require('../app/live-stream-protocol.ts');
const {chatBlocks,chatInline}=require('../app/chat-markdown.ts');
const {chatContainsAck,chatEnterSends,chatProviderCanSend,chatTextBytes,chatTextLimit,chatStatusIsPending}=require('../app/chat-policy.ts');
const {registrationFields}=require('../app/registration-policy.ts');
const {verifyNodeRelease,nodeUserCode,nodeTextBytes,nodeActiveTask,nodePngSource}=require('../app/node-policy.ts');
const {createCookieSession,readEmailSession,RENEW_WHEN_LEFT}=require('../app/cookie-session.ts');
const {authProblem,codeInput,emailInput,readChallenge}=require('../app/email-auth-policy.ts');
const {readWindowsPackage,verifiedWindowsRelease,windowsDownloadLimit,windowsReleaseFor,windowsReleaseKey}=require('../app/windows-download-policy.ts');
const {prefillDraft,prepareWorkflow,workflowFor}=require('../app/v2-workflow-policy.ts');
const policy=(studio,disable)=>platform=>studioPolicy(platform,new URL(studio),disable==='1');

test('email input and challenge follow the Core mailbox, OTP and delivery contract', () => {
  assert.equal(emailInput('  Alex.Test+tag@Example.X  '), 'alex.test+tag@example.x');
  for (const invalid of ['.a@b.test', 'a..b@c.test', 'a@-b.test', 'a@b.test@c.test', '用户@b.test']) {
    assert.equal(emailInput(invalid), null);
  }
  assert.equal(codeInput('验证码 ０１２-３４５'), '012345');
  const response = {challenge_id: 'ech_fixture', expires_in: 600, resend_after: 60, delivery: 'unknown'};
  assert.deepEqual(readChallenge(response, 'alex@example.test', 1000), {
    id: 'ech_fixture', email: 'alex@example.test', expiresAt: 601000, resendAt: 61000, delivery: 'unknown',
  });
  assert.equal(readChallenge({...response, delivery: 'failed'}, 'alex@example.test', 1000), null);
  assert.equal(authProblem({status: 429, retryAfter: 5}, 'start', 1000).waitUntil, 6000);
  assert.equal(authProblem({status: 400, code: 'code_expired'}, 'verify').next, 'resend');
  for (const code of ['invite_required', 'invalid_invite']) {
    assert.equal(authProblem({status: 400, code}, 'verify').next, 'invite');
  }
});

test('internal Windows release selection requires the internal channel, a member and a supported signature profile', () => {
  const digest = 'a'.repeat(64);
  const approved = {platform: 'windows', arch: 'amd64', url: '/api/node/downloads/windows', version: '2.0.0',
    profile: 'base', channel: 'internal-test', size_bytes: windowsDownloadLimit, sha256: digest,
    terms_version: 'internal-qa', terms_sha256: digest, manifest_sha256: digest};
  const legacy = {...approved, channel: undefined};
  assert.equal(windowsReleaseFor([approved], true, true), approved);
  assert.equal(windowsReleaseFor([approved], true, false), undefined);
  assert.equal(windowsReleaseFor([legacy], true, true), undefined);
  assert.equal(windowsReleaseFor([legacy], false, false), legacy);
  assert.notEqual(windowsReleaseKey(approved), windowsReleaseKey(legacy));
  assert.equal(verifiedWindowsRelease({...approved, unsigned: true}), null);
  assert.equal(verifiedWindowsRelease({...approved, size_bytes: windowsDownloadLimit + 1}), null);
  assert.equal(verifiedWindowsRelease({...approved, url: approved.url + '?bypass=1'}), null);
  const unsigned = {...approved, profile: 'cuda-unsigned-test', unsigned: true, distribution_policy: 'active-registered-opt-in-v1'};
  assert.equal(windowsReleaseFor([unsigned], true, true), unsigned);
  assert.equal(verifiedWindowsRelease({...unsigned, distribution_policy: undefined}), null);
});

test('Windows package transfer counts received bytes, rejects short and oversized bodies and cancels overflow', async () => {
  const body = (...chunks) => new ReadableStream({start(controller) {
    for (const chunk of chunks) controller.enqueue(Uint8Array.from(chunk));
    controller.close();
  }});
  const progress = [];
  assert.deepEqual(await readWindowsPackage(body([1], [2, 3, 4]), 4, value => progress.push(value)), Uint8Array.of(1, 2, 3, 4));
  assert.deepEqual(progress, [25, 100]);
  await assert.rejects(readWindowsPackage(body([1]), 2, () => {}), /下载不完整/);
  let canceled = false;
  const overflow = new ReadableStream({start(controller) {controller.enqueue(Uint8Array.of(1, 2));}, cancel() {canceled = true;}});
  await assert.rejects(readWindowsPackage(overflow, 1, () => {}), /大小不符/);
  assert.equal(canceled, true);
});

test('workflow preparation enforces code points, UTF-8, required sources and raw line breaks before creating an instance', () => {
  const copy = {id: 'copywriter', name: '商品文案', kind: 'copy'};
  const draft = {name: '', product: '🧪'.repeat(120), script: ''};
  assert.deepEqual(prepareWorkflow(copy, workflowFor(copy.id), draft).errors, {});
  assert.match(prepareWorkflow(copy, workflowFor(copy.id), {...draft, product: draft.product + '字'}).errors.product, /121 字 \/ 483 字节/);
  assert.match(prepareWorkflow(copy, workflowFor(copy.id), {...draft, name: '字'.repeat(67)}).errors.name, /200 字节/);
  assert.match(prepareWorkflow(copy, workflowFor(copy.id), {...draft, script: '字'.repeat(1501)}).errors.script, /1500 字/);
  const knowledge = {id: 'knowledge-digest', name: '知识检索摘要', kind: 'offline'};
  const source = '\n  原始标题\n\n保修需要订单号。\n  ';
  assert.equal(prepareWorkflow(knowledge, workflowFor(knowledge.id), {...draft, script: source}).instance.config.script, source);
  assert.match(prepareWorkflow(knowledge, workflowFor(knowledge.id), {...draft, script: '\n   \t'}).errors.script, /请粘贴/);
  assert.match(prepareWorkflow(knowledge, workflowFor(knowledge.id), {...draft, script: '字'.repeat(8001)}).errors.script, /24000 字节/);
  assert.match(prepareWorkflow(knowledge, workflowFor(knowledge.id), {...draft, script: '&'.repeat(5500)}).errors.script, /编码后的来源/);
  assert.deepEqual(prepareWorkflow(knowledge, workflowFor(knowledge.id), {...draft, script: 'a'.repeat(12000)}).errors, {});
});

test('manual and recommended offline workflows feed the topic without replacing any saved draft fields', () => {
  const csv = {id: 'csv-insights', name: 'CSV 数据洞察', kind: 'offline'};
  const blank = {name: '', product: '', script: ''};
  const manual = prefillDraft(csv, blank, '比较销售数据');
  assert.deepEqual(manual, {...blank, product: '比较销售数据'});
  assert.deepEqual(prefillDraft(csv, blank, '比较销售数据', {name: csv.name, product: csv.name, script: '不是 CSV'}), {...manual, name: csv.name});
  const saved = {name: '自定义任务', product: '分析地区', script: '地区,销售额\n北方,42\n'};
  assert.deepEqual(prefillDraft(csv, saved, '新的分析要求', {name: csv.name, product: '另一个主题', script: '别的正文'}), saved);
  const copy = {id: 'copywriter', name: '商品文案', kind: 'copy'};
  assert.equal(prefillDraft(copy, blank, '请用简洁语气').script, '请用简洁语气');
  assert.equal(prefillDraft(copy, blank, '请用简洁语气', {script: '推荐生成的成稿'}).script, '请用简洁语气');
  assert.equal(prefillDraft(copy, blank, '', {product: '字'.repeat(121)}).product.length, 121);
});

test('cookie renewal preserves the actor and an account change invalidates outstanding reads', async () => {
  const now = Date.parse('2027-01-01T00:00:00Z');
  const expiry = ms => new Date(now + ms).toISOString();
  const account = (tenant, expires_at) => ({
    tenant_id: tenant, display_name: tenant, balance_points: 30, available_points: 30, unit: 'points', demo: false, expires_at,
  });
  const first = account('fixture-a', expiry(RENEW_WHEN_LEFT - 1));
  const renewed = account('fixture-a', expiry(7 * 86400000));
  const switched = account('fixture-b', renewed.expires_at);
  let read = async () => first;
  let writes = 0;
  const state = createCookieSession({
    read: () => read(),
    renew: async () => {writes++; return renewed;},
    end: async () => {},
    exclusive: async task => {await task(); return true;},
    now: () => now,
    later: () => 1,
    cancel: () => {},
  });
  assert.throws(() => readEmailSession({...first, session_token: 'synthetic-should-be-rejected'}));
  await state.restore();
  const actor = state.actor();
  const requests = state.requestSignal();
  await state.keep();
  assert.equal(writes, 1);
  assert.equal(state.actor(), actor);
  assert.equal(state.requestSignal(), requests);
  assert.equal(requests.aborted, false);
  assert.equal(state.snapshot().session.expires_at, renewed.expires_at);

  let resolve;
  read = () => new Promise(done => {resolve = done;});
  const outstanding = state.check();
  const release = resolve;
  read = async () => switched;
  const changing = state.changedElsewhere();
  assert.equal(state.snapshot().session, null);
  assert.equal(requests.aborted, true);
  await changing;
  release(first);
  assert.equal(await outstanding, false);
  assert.notEqual(state.actor(), actor);
  assert.equal(state.requestSignal().aborted, false);
  assert.equal(state.snapshot().session.tenant_id, 'fixture-b');
  await state.signOut();
  assert.equal(state.snapshot().session, null);
});

test('providers are independently enabled and never implicitly selected',()=>{
  assert.deepEqual(modelOptions(null).map(x=>x.available),[false,false]);
  assert.deepEqual(modelOptions({hopsapi_available:true,k1kn_available:false}).map(x=>x.available),[true,false]);
  assert.deepEqual(modelOptions({hopsapi_available:false,k1kn_available:true,k1kn_model:'approved-model'}).map(x=>[x.available,x.model]),[[false,undefined],[true,'approved-model']]);
  assert.equal(isModelMode('copy'),false);
});

test('public HTTPS never embeds loopback, cleartext, same-host, or disabled Studio',()=>{
  const publicWeb={hostname:'market.example.test',protocol:'https:'};
  assert.equal(policy('http://127.0.0.1:17301')(publicWeb),false);
  assert.equal(policy('https://127.0.0.1:17301')(publicWeb),false);
  assert.equal(policy('http://studio.example.test')(publicWeb),false);
  assert.equal(policy('https://market.example.test:9443')(publicWeb),false);
  assert.equal(policy('https://market.example.test.:9443')(publicWeb),false);
  assert.equal(policy('https://studio.example.test','1')(publicWeb),false);
  assert.equal(policy('https://studio.example.test')(publicWeb),true);
});

test('private SSH tunnel permits distinct loopback hostnames without relaxing HTTPS',()=>{
  const tunnelWeb={hostname:'localhost',protocol:'http:'};
  assert.equal(policy('http://127.0.0.1:17301')(tunnelWeb),true);
  assert.equal(policy('http://localhost:17301')(tunnelWeb),false);
  assert.equal(policy('http://127.0.0.1:17301')({...tunnelWeb,protocol:'https:'}),false);
  assert.equal(policy('http://127.example.test:17301')(tunnelWeb),false);
});

test('bearer state is memory-only, expiry-aware and rejects stale-response invalidation',()=>{
  const first=memorySession(), freshPage=memorySession();
  const token='synthetic_fixture_0123456789abcdef';
  const renewed=token+'_new';
  const expires=new Date(Date.now()+60_000).toISOString();
  let invalidations=0;
  first.watch(()=>invalidations++);
  assert.equal(first.accept('bad header\ntoken',expires),false);
  assert.equal(first.accept(token,'2000-01-01T00:00:00Z'),false);
  assert.equal(first.accept(token,expires),true);
  assert.equal(freshPage.take(),undefined);
  assert.equal(first.accept(renewed,expires),true);
  first.invalidate(token);assert.equal(first.take(),renewed);
  first.invalidate(renewed);assert.equal(first.take(),undefined);
  assert.equal(invalidations,1);
});

test('GPU reservation and dispatch do not masquerade as verified compute or release',()=>{
  const result={source:'modal-gpu',device:'NVIDIA fixture',matrix:[[19,22],[43,50]]};
  const fixture={status:'SUCCEEDED',billable_started_at:'2026-07-01T12:00:00Z',execution_started_at:'2026-07-01T12:00:10Z',execution_finished_at:'2026-07-01T12:00:40Z',released_at:'2026-07-01T12:00:44Z',actual_total_fen:2000,release_verified:true,result};
  assert.match(gpuStatusLabels.DISPATCHED,/待核验/);
  assert.equal(verifiedGpuResult({...fixture,status:'RESERVED'}),null);
  assert.equal(verifiedGpuResult({...fixture,status:'DISPATCHED'}),null);
  assert.equal(verifiedGpuResult({...fixture,status:'RECONCILING'}),null);
  assert.equal(verifiedGpuResult({...fixture,release_verified:false}),null);
  assert.equal(verifiedGpuResult({...fixture,released_at:undefined}),null);
  assert.equal(verifiedGpuResult({...fixture,execution_finished_at:'2026-07-01T12:00:40.001Z'}),null);
  assert.equal(verifiedGpuResult({...fixture,actual_total_fen:2001}),null);
  assert.equal(verifiedGpuResult({...fixture,actual_total_fen:undefined}),null);
  assert.equal(verifiedGpuResult({...fixture,execution_started_at:undefined}),null);
  assert.equal(verifiedGpuResult({...fixture,billable_started_at:'2026-07-01T12:00:11Z'}),null);
  assert.deepEqual(gpuEvidenceTimings(fixture),{coldStart:null,billedStartup:10000,execution:30000,teardown:4000,billedTotal:44000});
  assert.equal(verifiedGpuResult({...fixture,result:{...result,source:'cpu'}}),null);
  assert.equal(verifiedGpuResult({...fixture,result:{...result,matrix:[[1,2],[3,4]]}}),null);
  assert.equal(verifiedGpuResult(fixture),result);
  assert.equal(canStopGpu({status:'RESERVED'}),true);
  assert.equal(canStopGpu({status:'DISPATCHED'}),true);
  assert.equal(canStopGpu({status:'STOPPING'}),false);
  assert.equal(canStopGpu({status:'DISPATCHED',stop_requested_at:'2026-07-01T12:00:00Z'}),false);
});

test('true native trial requires its own explicit Core entitlement, not private runtime readiness',()=>{
  assert.equal(canStartLiveTrial('digital-human',null),false);
  assert.equal(canStartLiveTrial('digital-human',{live_available:true,gpu_trial_available:true}),false);
  assert.equal(canStartLiveTrial('copywriter',{first_party_live_trial_available:true}),false);
  assert.equal(canStartLiveTrial('digital-human',{first_party_live_trial_available:true}),true);
  assert.deepEqual(liveTrialRequest,{mode:'live-trial',budget_points:0,consent:true,permissions:['media']});
});

test('public native media refuses absent, cleartext, or direct-only ICE policy',()=>{
  const approved={ice_transport_policy:'relay',ice_servers:[{urls:'turns:relay.fixture.test:5349?transport=tcp',username:'only-fixture',credential:'opaque-fixture'}]};
  assert.equal(validateTrialIce(null,true),null);
  assert.equal(validateTrialIce({...approved,ice_transport_policy:'all'},true),null);
  assert.equal(validateTrialIce({...approved,ice_servers:[]},true),null);
  assert.equal(validateTrialIce({...approved,ice_servers:[{...approved.ice_servers[0],credential:''}]},true),null);
  assert.equal(validateTrialIce({...approved,ice_servers:[{...approved.ice_servers[0],urls:'turn:relay.fixture.test:3478'}]},true),null);
  assert.equal(validateTrialIce({...approved,ice_servers:[{...approved.ice_servers[0],urls:'turns:relay.fixture.test:5349?transport=udp'}]},true),null);
  assert.equal(validateTrialIce(approved,true).iceTransportPolicy,'relay');
});

test('first-party stream frames split NDJSON without accepting oversized or malformed records',()=>{
  const frame=ndjsonFramer();
  assert.deepEqual(frame('{"type":"res'),[]);
  assert.deepEqual(frame('et","utterance":0}\r\n\n{"type":"state",'),['{"type":"reset","utterance":0}']);
  assert.deepEqual(frame('"status":"RUNNING"}\n').map(decodeLiveRecord),[{type:'state',status:'RUNNING'}]);
  assert.throws(()=>frame('a'.repeat(mediaLimits.lineChars+1)));
  assert.throws(()=>decodeLiveRecord('{"type":"media","utterance":1,"seq":301,"sample_rate":16000,"jpeg":"abcd","pcm":"abcd"}'));
  assert.throws(()=>decodeLiveRecord('{"type":"state","status":"OPTIMISTIC_FAKE"}'));
  assert.throws(()=>decodeLiveRecord('{"type":"media","utterance":1,"seq":1,"sample_rate":8000,"jpeg":"abcd","pcm":"abcd"}'));
  assert.equal(terminalLiveState('RECONCILING'),true);
  assert.equal(terminalLiveState('RUNNING'),false);
});

test('media validation enforces JPEG geometry and exact signed little-endian PCM',()=>{
  // JPEG SOI, three-component baseline SOF at 320x180, and EOI: header-only synthetic fixture.
  const header=Uint8Array.of(255,216,255,192,0,17,8,0,180,1,64,3,1,17,0,2,17,1,3,17,1,255,217);
  assert.equal(validateLiveJPEG(header),true);
  const wrong=header.slice();wrong[9]=8;assert.equal(validateLiveJPEG(wrong),false);
  assert.equal(validateLiveJPEG(header.slice(0,-2)),false);
  const bytes=Buffer.alloc(3200);bytes.writeInt16LE(-32768,0);bytes.writeInt16LE(32767,2);bytes.writeInt16LE(-16384,4);
  const pcm=pcmSamples(mediaBytes(bytes.toString('base64'),mediaLimits.pcmBytes,true));
  assert.equal(pcm.length,1600);
  assert.deepEqual(Array.from(pcm.slice(0,4)),[-1,32767/32768,-0.5,0]);
  assert.throws(()=>mediaBytes('@@#!',32));
  assert.throws(()=>mediaBytes(Buffer.alloc(3201).toString('base64'),3200,true));
  assert.throws(()=>mediaBytes(Buffer.alloc(3199).toString('base64'),3200,true));
});

test('generation zero is either initial open or final flush, and normal resets do not roll back',()=>{
  assert.equal(resetDecision(-1,0),'advance');
  assert.equal(resetDecision(0,0),'duplicate');
  assert.equal(resetDecision(0,1),'advance');
  assert.equal(resetDecision(2,1),'stale');
  assert.equal(resetDecision(2,2),'duplicate');
  assert.equal(resetDecision(3,0),'terminal');
});


test('generic chat UI enables only an explicitly chosen eligible service and checks UTF-8 budget',()=>{
  assert.equal(chatProviderCanSend(undefined),false);
  assert.equal(chatProviderCanSend({id:'hopsapi',available:false,remaining_today:1}),false);
  assert.equal(chatProviderCanSend({id:'hopsapi',available:true,remaining_today:0}),false);
  assert.equal(chatProviderCanSend({id:'hopsapi',available:true,remaining_today:1}),true);
  assert.equal(chatTextBytes(' 汉字\n 🚀 '),12);
  assert.ok(chatTextBytes('中'.repeat(1334))>chatTextLimit);
  assert.equal(chatStatusIsPending('RUNNING'),true);
  assert.equal(chatStatusIsPending('RECONCILING'),false);
});

test('chat Enter respects Chinese IME and keyboard newline modifiers',()=>{
  const enter={key:'Enter',keyCode:13,shiftKey:false,ctrlKey:false,altKey:false,metaKey:false,isComposing:false};
  assert.equal(chatEnterSends(enter,false),true);
  for(const modifiers of [{isComposing:true},{keyCode:229},{shiftKey:true},{ctrlKey:true},{metaKey:true},{altKey:true}])assert.equal(chatEnterSends({...enter,...modifiers},false),false);
  assert.equal(chatEnterSends(enter,true),false);
});

test('chat Markdown code/copy keeps raw content and does not interpret HTML or remote URLs',()=>{
  const prompt='# 示例\n\n- **重点**\n- `变量`\n\n```js\n  const html = "<script>fixture-only</script>";\n```\n\n![image](https://example.test/no-request) [bad](javascript:fixture)';
  const blocks=chatBlocks(prompt);
  assert.deepEqual(blocks.map(b=>b.kind),['heading','list','code','text']);
  assert.equal(blocks[2].code,'  const html = "<script>fixture-only</script>";');
  assert.deepEqual(chatInline(blocks[3].lines[0]),[{kind:'text',value:'![image](https://example.test/no-request) [bad](javascript:fixture)'}]);
  assert.deepEqual(chatInline(blocks[1].items[0]),[{kind:'bold',value:'重点'}]);
  assert.deepEqual(chatBlocks('~~~ts\n<svg onload=fixture>'),[{kind:'code',language:'ts',code:'<svg onload=fixture>'}]);
});

test('invite registration validates exact usernames and UTF-8 password length without storing credentials',()=>{
  const data={username:'user.fixture',password:'十二字节',confirm:'十二字节',invite:' inv_fixture_only '};
  assert.deepEqual(registrationFields(data),{username:'user.fixture',password:'十二字节',invite_code:'inv_fixture_only'});
  assert.equal(registrationFields({...data,username:'User.Fixture'}),null);
  assert.equal(registrationFields({...data,confirm:'different'}),null);
  assert.equal(registrationFields({...data,password:'中'.repeat(25),confirm:'中'.repeat(25)}),null);
  assert.equal(registrationFields({...data,invite:''}),null);
});


test('chat reconciles an older acknowledged run even when another tab already submitted a later turn',()=>{
  const messages=[{role:'user',run_id:'older'},{role:'assistant',run_id:'older'},{role:'user',run_id:'later'}];
  assert.equal(chatContainsAck(messages,'older'),true);
  assert.equal(chatContainsAck(messages,'later'),true);
  assert.equal(chatContainsAck(messages,'unknown'),false);
  assert.equal(chatContainsAck([{role:'assistant',run_id:'older'}],'older'),false);
  assert.equal(chatContainsAck(messages),false);
});


test('node releases are bounded checksummed files only at their exact same-origin platform path',()=>{
  const ready={platform:'windows',arch:'amd64',version:'0.2.0',url:'/api/node/downloads/windows',sha256:'A'.repeat(64),size_bytes:4915200};
  assert.equal(verifyNodeRelease(ready).sha256,'a'.repeat(64));
  for(const patch of [{arch:'arm64'},{version:'0.1.0'},{version:'0.2.1'},{version:'0.2.0-dev'},{version:'/arbitrary'},{platform:'linux'},{url:'//example.test/windows'},{url:'/api/node/downloads/windows?target=elsewhere'},{url:'/api/node/downloads/windows/../../evil'},{url:'/api/node/downloads/windows%2f'},{size_bytes:16*1024*1024+1},{sha256:'000'}])assert.equal(verifyNodeRelease({...ready,...patch}),null);
});

test('node pairing accepts only manually entered codes and only bounded PNG from node results',()=>{
  assert.equal(nodeUserCode(' abcde-23456 '),'ABCDE-23456');
  assert.equal(nodeUserCode('https://example.test/?code=ABCDE-23456'),null);
  assert.equal(nodeUserCode('ABCDE-00000'),null);
  assert.equal(nodeUserCode('ABCDI-23456'),null);
  assert.equal(nodeUserCode('ABCDO-23456'),null);
  assert.equal(nodeUserCode('ABCß-23456'),null);
  assert.equal(nodeTextBytes('你好'),6);
  assert.equal(nodeActiveTask('RECONCILING'),true);
  assert.equal(nodeActiveTask('SUCCEEDED'),false);
  const header=Buffer.from('89504e470d0a1a0a0000000d49484452000000a00000005a00000000000000000000000049454e44ae426082','hex');
  const data=header.toString('base64');
  assert.equal(nodePngSource(data),`data:image/png;base64,${data}`);
  const wrong=Buffer.from(header);wrong[19]=1;
  assert.equal(nodePngSource(wrong.toString('base64')),null);
  assert.equal(nodePngSource(Buffer.from('<svg onload="fixture-only" />').toString('base64')),null);
  assert.equal(nodePngSource(`data:image/png;base64,${data}`),null);
  assert.equal(nodePngSource(Buffer.alloc(65538).toString('base64')),null);
});

const {appSessionTerminal,appSessionTextBytes,decodeAppSessionRecord,ownMediaLimits,ownPcmSamples,validAppSessionText}=require('../app/app-session-protocol.ts');
test('owned session accepts separate sequenced A/V records and bounded NDJSON, never legacy records',()=>{
  const state={type:'state',generation:1,status:'READY'};
  const video={type:'video',generation:2,seq:1,data:'AAAA'};
  const video2={...video,seq:2};
  const audio={type:'audio',generation:2,seq:3,data:'AAAAAA=='};
  const wire=[state,video,video2,audio].map(x=>JSON.stringify(x)+'\n').join('');
  const lines=ndjsonFramer(ownMediaLimits.lineChars);
  assert.deepEqual([wire.slice(0,4),wire.slice(4,93),wire.slice(93)].flatMap(part=>lines(part).map(decodeAppSessionRecord)),[state,video,video2,audio]);
  for(const invalid of [{...video,generation:0},{...video,seq:0},{...audio,data:'A'.repeat(4273)},{...state,status:'RECONCILING'},{type:'media',utterance:2,seq:1},{type:'end',utterance:2}])assert.throws(()=>decodeAppSessionRecord(JSON.stringify(invalid)));
  assert.throws(()=>lines('A'.repeat(ownMediaLimits.lineChars+1)));
  assert.equal(appSessionTerminal('STOPPED'),true);
  assert.equal(appSessionTerminal('FAILED'),true);
  assert.equal(appSessionTerminal('READY'),false);
});
test('owned speech preserves exact inputs and PCM is variable-length signed LE',()=>{
  assert.equal(validAppSessionText(' 你好，AetherHub 🙂 '),true);
  assert.equal(appSessionTextBytes(' 你好 '),8);
  assert.equal(validAppSessionText('🙂'.repeat(120)),true);
  for(const text of ['', '  ', '汉'.repeat(121), 'line\nfeed','line\tfeed','a\0b','a\u0085b',String.fromCharCode(0xd800)])assert.equal(validAppSessionText(text),false);
  assert.deepEqual(Array.from(ownPcmSamples(Uint8Array.from([0,128,0,64,0,0]))),[-1,0.5,0]);
  for(const length of [0,3,3202])assert.throws(()=>ownPcmSamples(new Uint8Array(length)));
});


test('opt-in public registration omits only a truly empty invite and retains the old invite requirement by default',()=>{
  const person={username:'new-merchant',password:'valid-fixture-password',confirm:'valid-fixture-password',invite:''};
  assert.equal(registrationFields(person),null);
  assert.deepEqual(registrationFields(person,true),{username:person.username,password:person.password});
  assert.equal(registrationFields({...person,invite:'   '},true),null);
  assert.equal(registrationFields({...person,invite:'x'.repeat(129)},true),null);
  assert.equal(registrationFields({...person,invite:'code\nbody'},true),null);
  assert.equal(registrationFields({...person,invite:' supplied-invalid-code '},true).invite_code,'supplied-invalid-code');
  assert.equal(registrationFields({...person,confirm:'different'},true),null);
});

test('Windows publication must not display Linux even when a Linux metadata entry otherwise looks canonical',()=>{
  const linux={platform:'linux',arch:'amd64',version:'0.2.0',url:'/api/node/downloads/linux',sha256:'a'.repeat(64),size_bytes:8380000};
  assert.equal(verifyNodeRelease(linux),null);
});


const {canProbeModelService,modelPresetBases,readModelConnection,readModelServiceListing,reviewedModelEndpoint,usableCustomBase}=require('../app/model-service-policy.ts');
const modelFixture={id:'ms_'+'a'.repeat(48),name:'Fixture service',provider_kind:'openai-compatible',base_url:'https://models.example.test/v1',scope:'personal',credential_configured:true,revision:1,enabled:true,models:[{id:'mm_'+'b'.repeat(48),name:'Fixture model',model:'exact-model-id',enabled:true}]};
test('registry projection strips secret fields and rejects scope/ID mismatches, and availability is independent of metadata',()=>{
  const raw={...modelFixture,api_key:'synthetic-secret-not-a-real-key',models:[{...modelFixture.models[0],key:'another-unrendered-value'}]};
  const envelope={items:[raw],available:true,transport_available:false,inference_available:false,platform_manage_available:false,default:{service_id:raw.id,model_id:raw.models[0].id}};
  const list=readModelServiceListing(envelope,'personal');
  assert.deepEqual(list.items,[modelFixture]);
  assert.deepEqual(list.default,envelope.default);
  assert.equal(list.inference_available,false);assert.equal(canProbeModelService(list,list.items[0]),false);
  assert.equal(canProbeModelService({...list,transport_available:true},list.items[0]),false,'custom metadata remains save-only');
  const hops={...list.items[0],provider_kind:'hops',base_url:'https://hopsapi.com/v1'};
  assert.equal(canProbeModelService({...list,transport_available:true},hops),true);
  assert.equal(canProbeModelService({...list,transport_available:true},{...hops,credential_configured:false}),false);
  assert.equal(readModelServiceListing({...envelope,available:false},'personal').items.length,0);
  assert.equal(readModelServiceListing({...envelope,default:{...envelope.default,model_id:'mm_'+'c'.repeat(48)}},'personal').default,undefined);
  assert.throws(()=>readModelServiceListing(envelope,'platform'));
  assert.throws(()=>readModelServiceListing({...envelope,items:[raw,raw]},'personal'));
});
test('approved preset destination is exact, and custom is never outbound even when it copies the Hops URL',()=>{
  for(const [kind,base] of Object.entries(modelPresetBases)){
    assert.equal(reviewedModelEndpoint({provider_kind:kind,base_url:base}),base);
    for(const off of [base+'/',base+'/extra','https://models.example.test/v1',''])assert.equal(reviewedModelEndpoint({provider_kind:kind,base_url:off}),null);
  }
  assert.equal(modelPresetBases.hops,'https://hopsapi.com/v1');
  assert.equal(reviewedModelEndpoint({provider_kind:'openai-compatible',base_url:modelPresetBases.hops}),null);
});
test('registry treats metadata responses as bounded, never as an inference success or a key echo',()=>{
  assert.deepEqual(readModelConnection({status:'reachable',latency_ms:35,models:['a','a','b'],api_key:'never-render'}),{latency_ms:35,models:['a','b']});
  for(const response of [{status:'success',latency_ms:2,models:[]},{status:'reachable',latency_ms:-1,models:[]},{status:'reachable',latency_ms:2,models:['a\0b']},{status:'reachable',latency_ms:1,models:Array(257).fill('skipped')}])assert.equal(readModelConnection(response),null);
  assert.equal(usableCustomBase('https://models.example.test/v1'),true);
  for(const value of ['http://models.example.test/v1','https://a:p@models.example.test/v1','https://models.example.test/v1?foo=true','https://models.example.test/#frag',' https://models.example.test/v1'])assert.equal(usableCustomBase(value),false);
});


const {isModelInferenceId,modelTextBytes,readModelInference,readModelDispatch,readModelUsage,validModelInference,validModelInferenceTest}=require('../app/model-service-policy.ts');
const inferenceKey='mi_'+'0'.repeat(12)+'c'.repeat(36);
const sourceRef={scope:'personal',service_id:modelFixture.id,model_id:modelFixture.models[0].id,revision:modelFixture.revision};
const validInference={purpose:'chat',model_service:sourceRef,consent:true,idempotency_key:inferenceKey,messages:[{role:'user',content:'合成输入'},{role:'assistant',content:'合成历史'},{role:'user',content:'原样发送。'}]};
test('BYOK inference requires exact personal scope, current-looking version, consent, explicit key and bounded turns',()=>{
  assert.equal(isModelInferenceId(inferenceKey),true);assert.equal(modelTextBytes('合成'),6);
  assert.equal(validModelInference(validInference),true);
  assert.equal(validModelInference({...validInference,purpose:'copy',messages:[validInference.messages[0]]}),true);
  assert.equal(validModelInference({...validInference,purpose:'livetalking_text',messages:[validInference.messages[0]]}),true);
  assert.equal(validModelInferenceTest({model_id:sourceRef.model_id,revision:7,consent:true,idempotency_key:inferenceKey,text:'只发送这句。'}),true);
  for(const change of [{consent:false},{idempotency_key:'mi_short'},{model_service:{...sourceRef,scope:'platform'}},{model_service:{...sourceRef,revision:0}},{messages:[{role:'system',content:'not permitted'}]},{messages:[{role:'user',content:'🙂'.repeat(6145)}]},{messages:[{role:'user',content:'  '}]},{messages:[{role:'assistant',content:'not the first turn'}]},{purpose:'copy'},{purpose:'copy',messages:[{role:'user',content:'🙂'.repeat(1001)}]}])assert.equal(validModelInference({...validInference,...change}),false);
  const long=Array.from({length:9},(_,i)=>({role:i%2?'assistant':'user',content:'猫'.repeat(2500)}));
  assert.equal(validModelInference({...validInference,messages:long}),false);
});
test('BYOK usage and dispatch expose only provider-reported counts, no inferred totals, secrets or prior output',()=>{
  const usage={input_tokens:19,output_tokens:23,total_tokens:42,source:'provider_reported'};
  assert.deepEqual(readModelInference({text:'供应商回复',usage,wallet_points_charged:0,api_key:'not-rendered'}),{text:'供应商回复',usage,wallet_points_charged:0});
  assert.equal(readModelInference({text:'回复',wallet_points_charged:3}),null);
  assert.deepEqual(readModelDispatch({status:'confirmed',text:'never recovered',usage,wallet_points_charged:0}),{status:'confirmed',usage,wallet_points_charged:0});
  assert.deepEqual(readModelDispatch({status:'unknown',usage,wallet_points_charged:0}),{status:'unknown',wallet_points_charged:0});
  const entry={...usage,model_id:sourceRef.model_id,purpose:'inference_test',reported_at:'2026-12-22T11:30:00Z',wallet_points_charged:0};
  assert.deepEqual(readModelUsage({items:[{...entry,prompt:'not projected'}]}),[entry]);
  assert.equal(readModelUsage({items:[{...entry,source:'estimated'}]}),null);
  assert.equal(readModelUsage({items:Array(51).fill(entry)}),null);
});
