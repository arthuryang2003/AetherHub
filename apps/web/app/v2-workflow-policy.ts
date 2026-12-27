import type {Draft} from './workbench';

export type Workflow = {heading: string; product: string; script: string; method: string; action: string; result: string; sourceRequired: boolean; hint?: string};
const copy: Workflow = {heading: '填写商品信息', product: '商品与卖点', script: '写作要求', method: '站内模板', action: '生成商品文案', result: '商品文案', sourceRequired: false};
const csv: Workflow = {heading: '填写 CSV 分析任务', product: '分析主题', script: 'CSV 数据', method: '站内 CSV 分析', action: '分析 CSV', result: 'CSV 检查报告', sourceRequired: true,
  hint: '粘贴带表头的 CSV。支持 1–24 列和最多 500 行数据，每行列数须一致。'};
const knowledge: Workflow = {heading: '填写检索任务', product: '检索问题', script: '待检索原文', method: '站内原文检索', action: '检索原文', result: '原文检索结果', sourceRequired: true,
  hint: '粘贴有权使用的原文。保留空行和换行，方便用结果中的行号核对。'};

export function workflowFor(id: string, kind?: string) {
  if (id === 'csv-insights') return csv;
  if (id === 'knowledge-digest') return knowledge;
  if (id === 'copywriter' || kind === 'copy') return copy;
  return undefined;
}

export const taskAppName = (id: string) => ({copywriter: '商品文案', 'csv-insights': 'CSV 数据洞察', 'knowledge-digest': '知识检索摘要',
  livetalking: 'AI 数字人', 'digital-human': 'AI 数字人'} as Record<string,string>)[id] ?? id;

const encoder = new TextEncoder();
const inputSize = (value: string) => ({characters: [...value].length, bytes: encoder.encode(value).length});
const invalidText = /[\u0000\uD800-\uDFFF]/u;
const trimSpace = (value: string) => value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
const goJSONEscapes = /[<>&\u2028\u2029]/g;

export function prepareWorkflow(app: {id: string; name: string}, workflow: Workflow, draft: Draft) {
  const {product, script} = draft;
  const instance = {app_id: app.id, name: trimSpace(draft.name) || app.name, config: {product, script}};
  const errors: Partial<Record<keyof Draft, string>> = {};
  const productSize = inputSize(product);
  const sourceSize = inputSize(script);
  const sourceLimit = workflow.sourceRequired ? 12000 : 1500;
  if (invalidText.test(instance.name)) errors.name = '任务名称包含无效字符，请重新输入。';
  else if (encoder.encode(instance.name).length > 200) errors.name = '任务名称最多 200 字节，请缩短名称。';
  if (!trimSpace(product)) errors.product = `请填写${workflow.product}。`;
  else if (invalidText.test(product)) errors.product = `${workflow.product}包含无效字符，请重新输入。`;
  else if (productSize.characters > 120 || productSize.bytes > 480) {
    errors.product = `${workflow.product}最多 120 字且不超过 480 字节。当前 ${productSize.characters} 字 / ${productSize.bytes} 字节，请删减后继续。`;
  }
  if (workflow.sourceRequired && !trimSpace(script)) errors.script = `请粘贴${workflow.script}。`;
  else if (invalidText.test(script)) errors.script = `${workflow.script}包含无效字符，请核对后重新粘贴。`;
  else if (sourceSize.characters > sourceLimit || sourceSize.bytes > 24000) {
    errors.script = `${workflow.script}最多 ${sourceLimit} 字且不超过 24000 字节。当前 ${sourceSize.characters} 字 / ${sourceSize.bytes} 字节，请拆分后提交。`;
  } else if (workflow.sourceRequired) {
    // Core's JSON encoder escapes these characters before sending the 32 KiB Agents request.
    const request = JSON.stringify({app_id: app.id, product, prompt: script}).replace(goJSONEscapes,
      character => `\\u${character.charCodeAt(0).toString(16).padStart(4, '0')}`);
    if (encoder.encode(request).length > 32768) errors.script = '编码后的来源超过处理上限，请把来源拆成几段后分别提交。';
  }
  if (!errors.script && encoder.encode(JSON.stringify(instance)).length > 36000) errors.script = '任务内容超过请求上限，请拆分后提交。';
  return {instance, errors};
}

function seedField(current: string, proposed: unknown) {
  return current || (typeof proposed === 'string' && trimSpace(proposed) ? proposed : '');
}

export function prefillDraft(app: {id: string; name: string; kind: string}, current: Draft, intent: string, suggested?: Partial<Draft>): Draft {
  const workflow = workflowFor(app.id, app.kind);
  const topic = suggested?.product === app.name ? undefined : suggested?.product;
  const proposedProduct = workflow?.sourceRequired ? seedField('', topic) || intent : suggested?.product;
  return {
    name: seedField(current.name, suggested?.name),
    product: seedField(current.product, proposedProduct),
    // Only the user supplies source files. The copy brief comes from the task intent.
    script: workflow?.sourceRequired ? current.script : seedField(current.script, workflow ? intent : suggested ? suggested.script : intent),
  };
}
