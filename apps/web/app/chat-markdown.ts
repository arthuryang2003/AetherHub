export type ChatBlock = {kind:'text'|'quote';lines:string[]} | {kind:'heading';depth:number;text:string} | {kind:'list';ordered:boolean;items:string[]} | {kind:'code';language:string;code:string};
const fence=/^ {0,3}(`{3,}|~{3,})\s*([a-zA-Z0-9_.+-]{1,24})?\s*$/;
const heading=/^ {0,3}(#{1,6}) +(.+)$/;
const unordered=/^ {0,3}[-+*] +(.+)$/;
const ordered=/^ {0,3}\d{1,4}[.)] +(.+)$/;
const quote=/^ {0,3}> ?(.*)$/;

/** Bounded presentational Markdown. HTML, links, images and math are deliberately inert. */
export function chatBlocks(source:string):ChatBlock[]{
  const lines=source.slice(0,24_000).replace(/\r\n?/g,'\n').split('\n');
  const blocks:ChatBlock[]=[];
  for(let i=0;i<lines.length;){
    const line=lines[i++];
    if(!line.trim())continue;
    const mark=line.match(fence);
    if(mark){
      const close=new RegExp(`^ {0,3}${mark[1][0]}{${mark[1].length},}\\s*$`);const code=[];
      while(i<lines.length&&!close.test(lines[i]))code.push(lines[i++]);
      if(i<lines.length)i++;
      blocks.push({kind:'code',language:mark[2]||'',code:code.join('\n')});continue;
    }
    const head=line.match(heading);
    if(head){blocks.push({kind:'heading',depth:Math.min(head[1].length+2,6),text:head[2]});continue;}
    const bullet=line.match(ordered)||line.match(unordered);
    if(bullet){
      const counts=ordered.test(line), pattern=counts?ordered:unordered, items=[bullet[1]];
      while(i<lines.length){const match=lines[i].match(pattern);if(!match)break;items.push(match[1]);i++;}
      blocks.push({kind:'list',ordered:counts,items});continue;
    }
    const quoted=line.match(quote);
    if(quoted){const items=[quoted[1]];while(i<lines.length){const next=lines[i].match(quote);if(!next)break;items.push(next[1]);i++;}blocks.push({kind:'quote',lines:items});continue;}
    const group=[line];
    while(i<lines.length&&lines[i].trim()&&![fence,heading,ordered,unordered,quote].some(pattern=>pattern.test(lines[i])))group.push(lines[i++]);
    blocks.push({kind:'text',lines:group});
  }
  return blocks;
}
export type ChatInline={kind:'text'|'code'|'bold'|'em';value:string};
export function chatInline(text:string):ChatInline[]{
  const tokens:ChatInline[]=[];
  const pattern=/`([^`\n]+)`|\*\*([^*\n]+)\*\*|__([^_\n]+)__|\*([^*\n]+)\*/g;
  let cursor=0;
  for(const match of text.matchAll(pattern)){
    const index=match.index;
    if(index>cursor)tokens.push({kind:'text',value:text.slice(cursor,index)});
    tokens.push(match[1]!==undefined?{kind:'code',value:match[1]}:match[2]!==undefined||match[3]!==undefined?{kind:'bold',value:match[2]??match[3]}:{kind:'em',value:match[4]});
    cursor=index+match[0].length;
  }
  if(cursor<text.length)tokens.push({kind:'text',value:text.slice(cursor)});
  return tokens;
}
