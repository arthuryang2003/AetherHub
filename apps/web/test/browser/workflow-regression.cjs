const assert = require('node:assert/strict');
const {join} = require('node:path');

const product = 'textarea[name=product]';
const source = 'textarea[name=script]';
const query = 'textarea[aria-label="描述你的任务"]';
const selection = 'select[aria-label="选择应用"]';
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
  await page.until(`!!document.querySelector(${JSON.stringify(selection)})?.querySelector('option[value="${app}"]')`, 'app is available in the catalog');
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

async function workflowRegression(page, origin, evidence, prefix) {
  const initialWrites = countWrites(page);
  await page.goto(`${origin}/dashboard/apps/copywriter`);
  const validProduct = '🧪'.repeat(120);
  await fill(page, product, validProduct + '字');
  await page.click('查看费用并确认');
  await page.text('当前 121 字 / 483 字节，请删减后继续');
  assert.equal(await value(page, product), validProduct + '字');
  assert.equal(countWrites(page), initialWrites);
  await page.shot(join(evidence, `${prefix}-copywriter-121.png`));
  await fill(page, product, validProduct);
  await page.click('查看费用并确认');
  await page.text('确认生成商品文案');
  await page.click('确认生成');
  await page.until('document.querySelector(".av-outcome [role=status]")?.textContent === "已完成"', 'copywriter finished with 120 Unicode code points');
  await page.click('查看运行记录');
  await page.text('原始输入');
  assert.equal(await page.evaluate('document.querySelector(".av-run-input dd").textContent'), validProduct);

  await page.click('新任务');
  const manualIntent = '比较线上和门店销售额';
  await fill(page, query, manualIntent);
  await page.until(`!!document.querySelector(${JSON.stringify(selection)})?.querySelector('option[value="csv-insights"]')`, 'CSV visible in manual selection');
  await page.evaluate(`{
    const input = document.querySelector(${JSON.stringify(selection)});
    input.value = 'csv-insights';
    input.dispatchEvent(new Event('change', {bubbles: true}));
  }`);
  await page.click('打开所选应用');
  await at(page, '/dashboard/apps/csv-insights');
  await page.text('CSV 数据（必填）');
  assert.equal(await value(page, product), manualIntent);
  assert.equal(await value(page, source), '');
  const beforeCsv = countWrites(page);
  await fill(page, source, ' \n  ');
  await page.click('查看费用并确认');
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
  await page.click('查看费用并确认');
  await page.text('本次最多冻结 3 点，成功扣 3 点');
  await page.shot(join(evidence, `${prefix}-csv-confirmation.png`));
  await page.click('确认分析 CSV');
  await page.text('数据行：160');
  await openHistory(page, 'CSV 数据', csv, '数据行：160');

  await page.click('新任务');
  const topic = '检索原文：保修需要什么';
  await recommend(page, topic, 'knowledge-digest', '知识检索摘要');
  await page.text('待检索原文（必填）');
  assert.equal(await value(page, product), topic);
  assert.equal(await value(page, source), '');
  const beforeKnowledge = countWrites(page);
  await page.click('查看费用并确认');
  await page.text('请粘贴待检索原文');
  await fill(page, source, documentText);
  await page.click('查看费用并确认');
  await page.text('确认检索原文');
  assert.equal(countWrites(page), beforeKnowledge);
  await page.click('确认检索原文');
  await page.text('[原文第 4 行]');
  await openHistory(page, '待检索原文', documentText, '[原文第 4 行]');
  await page.shot(join(evidence, `${prefix}-knowledge-history.png`));
  const finished = countWrites(page);
  assert.equal(finished - initialWrites, 6, 'Three accepted workflows each create one instance and run');
  await page.click('运行记录');
  await page.text('CSV 数据洞察');
  await page.text('知识检索摘要');
  await page.evaluate('history.back()');
  await page.text('[原文第 4 行]');
  assert.equal(countWrites(page), finished, 'Opening history stays read-only');
}

module.exports = {workflowRegression};
