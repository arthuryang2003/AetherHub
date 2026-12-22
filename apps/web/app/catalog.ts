import type {App} from './api-client';

export const LIVETALKING_INTRO='你好，欢迎来到 AetherHub！在这里，你可以逛逛应用商店，找到适合自己的 AI 助手，和它对话、整理思路、创作内容。现在就从一个问题开始吧！';

export const categoryNames:Record<string,string> = {
  live:'实时交互', copy:'内容创作', content:'内容创作', research:'市场调研', knowledge:'知识库',
  video:'视频创作', image:'商品视觉', vision:'商品视觉', automation:'业务自动化', productivity:'效率工具',
  data:'数据分析', analytics:'数据分析', media:'实时交互', commerce:'电商运营', utility:'效率工具',
};
export const categoryOf = (app:App) => app.category||app.kind;
export const categoryName = (key:string) => categoryNames[key]||key;

const details:Record<string,{source?:string;license?:string;material:string;boundary:string;sample:{name:string;product:string;script:string}}> = {
  'digital-human':{source:'https://github.com/lipku/LiveTalking',license:'Apache-2.0（仅源码）',material:'商品名或主题、本人有权使用的台词。也可直接用内置样例。',boundary:'只向工作台输出音视频，不连接第三方直播账户，不提供公开推流。网页试播使用模拟形象和系统语音。',sample:{name:'我的数字人直播间',product:'AetherHub 网站介绍',script:LIVETALKING_INTRO}},
  copywriter:{material:'商品名称、卖点或写作要求。也可使用店铺自有资料。',boundary:'本地模板不是外部模型推理；文本需人工核对，不会自动发布。',sample:{name:'我的商品文案',product:'户外随行水杯',script:'写一份新品上架简介，语气简洁，避免未经验证的性能描述。'}},
  'csv-insights':{material:'粘贴含英文或中文表头的 CSV 文本，例如地区、品类、销售额。请避免提供敏感数据。',boundary:'本地计算数值统计和分组摘要；不联网，也不会修改原始数据。',sample:{name:'示例 · 渠道销售分析',product:'比较各渠道销售额',script:'渠道,销售额\n线上,98\n门店,56\n线上,154\n门店,72'}},
  'knowledge-digest':{material:'一段有权使用的源文档和一个希望定位答案的问题。保留原始换行以便查看行号。',boundary:'本地摘录匹配行，不联网或编造出处。源文档未覆盖的问题可能没有答案。',sample:{name:'示例 · 售后政策检索',product:'如何办理保修？',script:'1. 自签收日起一年内提供产品保修。\n2. 保修申请须提供订单编号与故障照片。\n3. 非正常使用造成的损坏不在保修范围。'}},
};
export const isOwnGpuApp=(app:App)=>app.id==='livetalking'||app.id==='digital-human';
export const appDetail = (app:App) => details[app.id] || (app.id==='livetalking'?details['digital-human']:undefined) || {material:'在工作台填写任务主题和正文。不上传无权使用的资料。',boundary:'仅提供当前已接入的本地处理能力，不推定联网、调用第三方模型或在外部站点执行操作。',sample:{name:app.name,product:'示例任务',script:''}};

// Product directions, deliberately separate from the live Core catalog. Nothing here can start a run.
export const candidates = [
  {id:'gpt-researcher', name:'市场调研与资料溯源', project:'GPT Researcher',category:'research',description:'按课题组织多源信息和引用，便于核对原始出处。'},
  {id:'ragflow', name:'企业文档知识库', project:'RAGFlow',category:'knowledge',description:'对产品手册和企业资料建立知识库，回答时定位原文片段。'},
  {id:'videolingo', name:'多语种视频译制', project:'VideoLingo',category:'video',description:'规划字幕校对、术语表和多语种配音工作流。'},
  {id:'iopaint', name:'商品图像精修', project:'IOPaint',category:'image',description:'通过独立画板选择区域，局部擦除或重绘。'},
] as const;
