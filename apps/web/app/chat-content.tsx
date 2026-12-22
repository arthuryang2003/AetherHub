'use client';

import {Check,Copy} from 'lucide-react';
import {Fragment,useState} from 'react';
import {chatBlocks,chatInline} from './chat-markdown';

const heads={3:'h3',4:'h4',5:'h5',6:'h6'} as const;
const inline=(value:string)=>chatInline(value).map((token,i)=>token.kind==='code'?<code key={i}>{token.value}</code>:token.kind==='bold'?<strong key={i}>{token.value}</strong>:token.kind==='em'?<em key={i}>{token.value}</em>:<Fragment key={i}>{token.value}</Fragment>);
const lineNodes=(lines:string[])=>lines.map((line,i)=><Fragment key={i}>{i>0&&<br/>}{inline(line)}</Fragment>);

function CodeBlock({language,code}:{language:string;code:string}){
  const [status,setStatus]=useState('');
  const copy=async()=>{try{await navigator.clipboard.writeText(code);setStatus('已复制');}catch{setStatus('无法复制，请手动选中代码。');}};
  return <figure className="chat-code"><figcaption><span>{language||'代码'}</span><button type="button" className="button outline small-button" onClick={()=>void copy()}>{status==='已复制'?<Check size={13}/>:<Copy size={13}/>} 复制代码</button><span className="chat-code-status" aria-live="polite">{status}</span></figcaption><pre><code>{code}</code></pre></figure>;
}

export function ChatContent({text}:{text:string}){
  return <div className="chat-content">{chatBlocks(text).map((block,index)=>{
    if(block.kind==='code')return <CodeBlock key={index} code={block.code} language={block.language}/>;
    if(block.kind==='heading'){const Head=heads[block.depth as keyof typeof heads]||'h6';return <Head key={index}>{inline(block.text)}</Head>;}
    if(block.kind==='list'){const List=block.ordered?'ol':'ul';return <List key={index}>{block.items.map((item,i)=><li key={i}>{inline(item)}</li>)}</List>;}
    return block.kind==='quote'?<blockquote key={index}>{lineNodes(block.lines)}</blockquote>:<p key={index}>{lineNodes(block.lines)}</p>;
  })}</div>;
}
