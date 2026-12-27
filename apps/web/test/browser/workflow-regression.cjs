const assert = require('node:assert/strict');
const {join} = require('node:path');

const product = 'textarea[name=product]';
const source = 'textarea[name=script]';
const query = 'textarea[aria-label="描述你的任务"]';
const selection = 'select[aria-label="选择模型或应用"]';
const csv = '渠道,销售额\n' + Array.from({length: 160}, (_, index) => `${index % 2 ? '线上' : '门店'},${index + 1}`).join('\n') + '\n';
const documentText = '\n  合成售后政策\n\n保修需要提供订单编号。\n  \n';

async function fill(page, selector, value) {
  await page.focus(selector);
  await page.key('a', 2);
  await page.type(value);
}

const value = (page, selector) => page.evaluate(`document.querySelector(${JSON.stringify(selector)}).value`);
const countWrites = page => page.requests.filter(request => request.method === 'POST' && /\/api\/(instances|runs)$/.test(request.url)).length;
const at = (page, path) => page.until(`location.pathname === ${JSON.stringify(path)}`, path);

async function recommend(page, intent, app, title) {
  await fill(page, query, intent);
  await page.until(`!!document.querySelector(${JSON.stringify(selection)})?.querySelector('option[value="app:${app}"]')`, 'app is available in the catalog');
  await page.click('帮我推荐');
  const path = `/dashboard/apps/${app}`;
  await page.until(`location.pathname === ${JSON.stringify(path)} || !!document.querySelector('.av-candidates')`, 'recommendation results');
  if (await page.evaluate('!!document.querySelector(".av-candidates")')) {
    await page.evaluate(`Array.from(document.querySelectorAll('.av-candidates article')).find(card => card.querySelector('h2').textContent === ${JSON.stringify(title)}).querySelector('button').click()`);
  }
  await at(page, path);
}

async function openHistory(page, sourceLabel, original, output) {
  await page.click('查看运行记录');
  await page.text('原始输入');
  await page.text(sourceLabel);
  await page.text(output);
  assert.equal(await page.evaluate('document.querySelector(".av-run-input dd:last-child").textContent'), original);
}

function assertFreeWallet(wallet) {
  assert.equal(wallet.unit, 'points');
  assert.deepEqual([wallet.balance_points, wallet.available_points, wallet.held_points], [30, 30, 0]);
  assert.deepEqual(wallet.precision, {unit: 'point_minor', scale: 100, balance_minor: 3000, available_minor: 3000, held_minor: 0});
  assert.deepEqual(wallet.items.map(row => [row.type, row.amount_points]), [['credit', 30]]);
  assert.deepEqual(wallet.items_minor.map(row => [row.type, row.amount_minor]), [['credit', 3000]]);
}

async function freeWallet(page, before) {
  const wallet = await page.evaluate('fetch("/api/wallet", {cache:"no-store"}).then(r => r.ok && r.json())');
  assertFreeWallet(wallet);
  if (before) assert.deepEqual(wallet, before, 'Free runs must leave the entire wallet and both ledgers unchanged');
  return wallet;
}

async function freeDialog(page, action) {
  await page.text('免费执行，不扣除平台积分');
  await page.click(action);
  await page.until('document.querySelector("dialog[open] #av-template-confirm-title")?.textContent === ' + JSON.stringify(action),
    'free workflow confirmation');
  await page.text('本次免费执行，不冻结也不扣除积分');
}

function verifyFreeRun(run, submission, app, status) {
  assert.equal(run.app_id, app);
  assert.equal(run.instance_id, submission.instance_id);
  assert.equal(run.mode, 'copy');
  assert.equal(run.unit, 'points');
  assert.equal(run.budget_points, 0);
  assert.equal(run.spent_points, 0);
  if (status) assert.equal(run.status, status);
}

async function freeReceipt(page, before, app, {status = 'SUCCEEDED', recovered = false} = {}) {
  const submissions = page.requests.filter(r => r.method === 'POST' && new URL(r.url).pathname === '/api/runs');
  const request = submissions.at(-1);
  const {postData} = await page.cdp('Network.getRequestPostData', {requestId: request.requestId});
  const submission = JSON.parse(postData);
  assert.ok(submission.instance_id);
  assert.deepEqual(submission, {instance_id: submission.instance_id, mode: 'copy', budget_points: 0, permissions: []});
  const keys = submissions.map(r => Object.entries(r.headers).find(([k]) => k.toLowerCase() === 'idempotency-key')?.[1]);
  assert.ok(keys.every(Boolean) && new Set(keys).size === keys.length, 'each submission needs a fresh idempotency key');
  const receiptRequest = recovered ? page.requests.findLast(r => new URL(r.url).pathname === '/api/runs/by-idempotency-key') : request;
  const {body, base64Encoded} = await page.cdp('Network.getResponseBody', {requestId: receiptRequest.requestId});
  const receipt = JSON.parse(base64Encoded ? Buffer.from(body, 'base64').toString('utf8') : body);
  verifyFreeRun(receipt, submission, app);
  const id = await page.evaluate('document.querySelector(".av-outcome a")?.pathname.split("/").pop()');
  assert.ok(id && id === receipt.id, 'displayed run and receipt match');
  const path = '/api/runs/' + encodeURIComponent(id);
  const detail = await page.evaluate('fetch(' + JSON.stringify(path) + ', {cache:"no-store"}).then(r => r.ok && r.json())');
  assert.equal(detail.id, id);
  verifyFreeRun(detail, submission, app, status);
  if (status === 'SUCCEEDED') {
    assert.equal(detail.result.source, app === 'copywriter' ? 'template' : 'offline');
    assert.ok(detail.result.text.trim());
    assert.equal(await page.evaluate('document.querySelector(".av-outcome .copy-result pre")?.textContent'), detail.result.text);
  } else assert.ok(!detail.result);
  await freeWallet(page, before);
}

async function workflowRegression(page, origin, evidence, prefix) {
  const wallet = await freeWallet(page);
  const initialWrites = countWrites(page);
  await page.goto(`${origin}/dashboard/apps/copywriter`);
  const validProduct = '🧪'.repeat(120);
  await fill(page, product, validProduct + '字');
  await page.click('确认生成商品文案');
  await page.text('当前 121 字 / 483 字节，请删减后继续');
  assert.equal(await value(page, product), validProduct + '字');
  assert.equal(countWrites(page), initialWrites);
  await page.shot(join(evidence, `${prefix}-copywriter-121.png`));
  await fill(page, product, validProduct);
  await freeDialog(page, '确认生成商品文案');
  await page.click('确认生成');
  await page.until('document.querySelector(".av-outcome [role=status]")?.textContent === "已完成"', 'copywriter finished with 120 Unicode code points');
  await freeReceipt(page, wallet, 'copywriter');
  await page.click('查看运行记录');
  await page.text('原始输入');
  assert.equal(await page.evaluate('document.querySelector(".av-run-input dd").textContent'), validProduct);

  await page.click('新任务');
  const manualIntent = '比较线上和门店销售额';
  await fill(page, query, manualIntent);
  await page.until(`!!document.querySelector(${JSON.stringify(selection)})?.querySelector('option[value="app:csv-insights"]')`, 'CSV visible in manual selection');
  await page.evaluate(`{
    const input = document.querySelector(${JSON.stringify(selection)});
    input.value = 'app:csv-insights';
    input.dispatchEvent(new Event('change', {bubbles: true}));
  }`);
  await page.click('打开所选应用');
  await at(page, '/dashboard/apps/csv-insights');
  await page.text('CSV 数据（必填）');
  assert.equal(await value(page, product), manualIntent);
  assert.equal(await value(page, source), '');
  const beforeCsv = countWrites(page);
  await fill(page, source, ' \n  ');
  await page.click('确认分析 CSV');
  await page.text('请粘贴CSV 数据');
  assert.equal(countWrites(page), beforeCsv);
  await fill(page, source, csv);
  await fill(page, 'input[name=name]', '渠道对比的合成任务');
  await page.click('新任务');
  await recommend(page, '检查 CSV 表格的缺失值和重复行', 'csv-insights', 'CSV 数据洞察');
  await page.text('填写 CSV 分析任务');
  assert.equal(await value(page, product), manualIntent);
  assert.equal(await value(page, source), csv);
  assert.equal(await value(page, 'input[name=name]'), '渠道对比的合成任务');
  assert.equal(countWrites(page), beforeCsv);
  await freeDialog(page, '确认分析 CSV');
  await page.shot(join(evidence, `${prefix}-csv-confirmation.png`));
  await page.click('确认分析 CSV');
  await page.text('数据行：160');
  await freeReceipt(page, wallet, 'csv-insights');
  await openHistory(page, 'CSV 数据', csv, '数据行：160');

  await page.click('新任务');
  const topic = '检索原文：保修需要什么';
  await recommend(page, topic, 'knowledge-digest', '知识检索摘要');
  await page.text('待检索原文（必填）');
  assert.equal(await value(page, product), topic);
  assert.equal(await value(page, source), '');
  const beforeKnowledge = countWrites(page);
  await page.click('确认检索原文');
  await page.text('请粘贴待检索原文');
  await fill(page, source, documentText);
  await freeDialog(page, '确认检索原文');
  assert.equal(countWrites(page), beforeKnowledge);
  await page.click('确认检索原文');
  await page.text('[原文第 4 行]');
  await freeReceipt(page, wallet, 'knowledge-digest');
  await openHistory(page, '待检索原文', documentText, '[原文第 4 行]');
  await page.shot(join(evidence, `${prefix}-knowledge-history.png`));
  const finished = countWrites(page);
  assert.equal(finished - initialWrites, 6, 'Three accepted workflows each create one instance and run');
  await page.click('运行记录');
  await page.text('CSV 数据洞察');
  await page.text('知识检索摘要');
  await page.evaluate('history.back()');
  await page.text('[原文第 4 行]');
  await freeWallet(page, wallet);
  assert.equal(countWrites(page), finished, 'Opening history stays read-only');
}

module.exports = {workflowRegression, freeDialog, freeReceipt, freeWallet, assertFreeWallet, verifyFreeRun};
