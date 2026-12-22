'use client';

import {ArrowRight,Bot,Clock3,History,LoaderCircle,MessageCircle,Plus,RefreshCw,Send,Shield,Sparkles,Trash2,X} from 'lucide-react';
import {useCallback,useEffect,useRef,useState} from 'react';
import './chat.css';
import {errorText,points,STATUS_TEXT,when} from './api-client';
import type {Session} from './api-client';
import {chatApi} from './chat-client';
import type {ChatConversation,ChatMessage,ChatSummary} from './chat-client';
import {ChatContent} from './chat-content';
import {buildChatModelTurns,chatProviderLabel,chatStatusIsPending,chatTextBytes,chatTextLimit} from './chat-policy';
import {ModelRequestConsent,ModelRequestReceipt,ModelRunSelector,useModelConsent,useModelDispatch,useModelRunSelector} from './model-run-selector';

const suggestions=[{label:'解释一个概念',text:'请用生活中的例子解释什么是机会成本。'},{label:'梳理一份计划',text:'帮我安排一周的入门摄影练习，每天 20 分钟。'},{label:'比较两个方案',text:'用表格比较本地备份和云端备份的优缺点。'}];
const order=(entries:ChatSummary[])=>[...entries].sort((a,b)=>Date.parse(b.updated_at)-Date.parse(a.updated_at));
type Notice={type:'error'|'note';text:string};

function CompletionState({message}:{message:ChatMessage}){
  if(!message?.status||message.status==='SUCCEEDED')return null;
  const status=message.status;
  if(chatStatusIsPending(status))return <div className="chat-run" role="status"><LoaderCircle size={15}/> {STATUS_TEXT[status]} · 等待完整回复</div>;
  if(status==='RECONCILING')return <div className="chat-run warning" role="status"><Clock3 size={15}/> 上游回执未确认。请查看最新状态；平台不会自动重发、改用其他模型或把本次标成成功。</div>;
  return <div className="chat-run muted" role="status">{STATUS_TEXT[status]}{status==='FAILED'?' · 未收到模型回复':''}{message.error?` · ${message.error}`:''}</div>;
}

export function ChatWorkspace({touch}:{session:Session;touch:()=>void}){
  const [items,setItems]=useState<ChatSummary[]>([]),[selected,setSelected]=useState<string|null>(null),[conversation,setConversation]=useState<ChatConversation|null>(null);
  const [busy,setBusy]=useState<'create'|'delete'|''>(''),[loading,setLoading]=useState(true),[reading,setReading]=useState(false),[mobileHistory,setMobileHistory]=useState(false);
  const [notice,setNotice]=useState<Notice|null>(null),[historyProblem,setHistoryProblem]=useState(''),[detailProblem,setDetailProblem]=useState('');
  const [deleteId,setDeleteId]=useState<string|null>(null);
  const alive=useRef(false),sel=useRef<string|null>(null),lock=useRef(false),detailSerial=useRef(0),listSerial=useRef(0);
  const feed=useRef<HTMLDivElement>(null),scrollNext=useRef(true),deleteDialog=useRef<HTMLDialogElement>(null);
  const itemsRef=useRef(items);itemsRef.current=items;

  const remember=useCallback((summary:ChatSummary)=>setItems(current=>order([summary,...current.filter(item=>item.id!==summary.id)])),[]);
  const choose=useCallback((id:string|null)=>{
    if(sel.current!==id){sel.current=id;detailSerial.current++;setConversation(null);setNotice(null);setDetailProblem('');setSelected(id);scrollNext.current=true;}
    setMobileHistory(false);
  },[]);
  const refreshList=useCallback(async(signal?:AbortSignal,openInitial=false)=>{
    const serial=++listSerial.current;setLoading(true);
    try{
      const list=order((await chatApi.list(signal)).items||[]);
      if(!alive.current||signal?.aborted||serial!==listSerial.current)return;
      setItems(list);setHistoryProblem('');
      if(openInitial&&!sel.current&&list[0])choose(list[0].id);
    }catch(error){if(alive.current&&!signal?.aborted&&serial===listSerial.current)setHistoryProblem(errorText(error));}
    finally{if(alive.current&&!signal?.aborted&&serial===listSerial.current)setLoading(false);}
  },[choose]);
  const inspect=useCallback(async(id:string,signal?:AbortSignal)=>{
    const serial=++detailSerial.current;
    try{
      const value=await chatApi.get(id,signal);
      if(!alive.current||signal?.aborted||sel.current!==id||serial!==detailSerial.current)return;
      if(value.id!==id||!Array.isArray(value.messages))throw new Error('平台返回了不匹配的对话记录。');
      setConversation(value);setDetailProblem('');
      const previous=itemsRef.current.find(item=>item.id===value.id);
      if(!previous||previous.updated_at!==value.updated_at||previous.title!==value.title){const {messages:_,...summary}=value;remember(summary);}
      return value;
    }catch(error){if(alive.current&&!signal?.aborted&&sel.current===id&&serial===detailSerial.current)setDetailProblem(errorText(error));}
    finally{if(alive.current&&!signal?.aborted&&sel.current===id&&serial===detailSerial.current)setReading(false);}
  },[remember]);
  useEffect(()=>{
    alive.current=true;const controller=new AbortController();void refreshList(controller.signal,true);
    return()=>{alive.current=false;controller.abort();detailSerial.current++;listSerial.current++;};
  },[refreshList]);
  useEffect(()=>{
    if(!selected){setReading(false);return;}
    const controller=new AbortController();setReading(true);void inspect(selected,controller.signal);
    return()=>controller.abort();
  },[selected,inspect]);

  const display=conversation?.id===selected?conversation:null;
  const messages=display?.messages||[];
  let lastUser:ChatMessage|undefined;
  for(let i=messages.length-1;i>=0;i--){if(messages[i].role==='user'){lastUser=messages[i];break;}}
  const running=chatStatusIsPending(lastUser?.status),reconcile=lastUser?.status==='RECONCILING';
  useEffect(()=>{
    if(!selected||!running&&!reconcile)return;
    const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const update=async()=>{await inspect(selected,controller.signal);if(!controller.signal.aborted)timer=setTimeout(()=>void update(),reconcile?5000:1500);};
    timer=setTimeout(()=>void update(),reconcile?5000:1500);
    return()=>{controller.abort();if(timer)clearTimeout(timer);};
  },[selected,running,reconcile,inspect]);
  const refreshWallet=useRef(touch);refreshWallet.current=touch;
  useEffect(()=>{if(lastUser?.run_id&&lastUser.status)refreshWallet.current();},[lastUser?.run_id,lastUser?.status]);
  useEffect(()=>{if(scrollNext.current&&feed.current)feed.current.scrollTop=feed.current.scrollHeight;},[selected,messages.length,lastUser?.status]);
  useEffect(()=>{
    if(deleteId&&!deleteDialog.current?.open)deleteDialog.current?.showModal();
    if(!deleteId&&deleteDialog.current?.open)deleteDialog.current.close();
  },[deleteId]);

  const newConversation=async()=>{
    if(lock.current)return;
    const key=globalThis.crypto?.randomUUID?.();if(!key){setNotice({type:'error',text:'当前页面无法生成安全请求编号，请使用受信任的站点入口。'});return;}
    lock.current=true;setBusy('create');setNotice(null);
    try{const value=await chatApi.create(key);if(!alive.current)return;listSerial.current++;setLoading(false);remember(value);choose(value.id);setConversation({...value,messages:[]});}
    catch(error){if(alive.current){setNotice({type:'error',text:`无法确认新对话：${errorText(error)} 可刷新历史。`});void refreshList();}}
    finally{if(alive.current){lock.current=false;setBusy('');}}
  };
  const deleteCurrent=async()=>{
    const id=deleteId;if(!id||lock.current)return;lock.current=true;setBusy('delete');setNotice(null);
    try{
      await chatApi.remove(id);if(!alive.current)return;
      listSerial.current++;setLoading(false);setItems(current=>current.filter(item=>item.id!==id));
      if(sel.current===id)choose(null);
      setDeleteId(null);setNotice({type:'note',text:'对话已删除。此前的运行账本和额度使用记录不会被清除。'});touch();
    }catch(error){if(alive.current){setDeleteId(null);setNotice({type:'error',text:errorText(error)});void refreshList();}}
    finally{if(alive.current){lock.current=false;setBusy('');}}
  };
  const refresh=()=>{void refreshList();if(sel.current)void inspect(sel.current);};
  const currentTitle=display?.title||items.find(item=>item.id===selected)?.title||'新对话';
  const noMessages=!reading&&!detailProblem&&!messages.length;

  return <section className="chat-workspace page-enter" aria-label="通用 AI 对话">
    <header className="chat-intro"><div><div className="eyebrow"><MessageCircle size={15}/> AETHERHUB / AI CHAT</div><h1>AI 对话<span>.</span></h1><p>使用个人模型开始本页对话，或查看以前保存的记录。两者不会自动共享内容。</p></div><button type="button" className="button outline chat-history-toggle" onClick={()=>setMobileHistory(value=>!value)} aria-expanded={mobileHistory} aria-controls="chat-history"><History size={16}/> 对话历史</button></header>
    <ByokChat/>
    <div className="chat-shell">
      <aside id="chat-history" className={`chat-history ${mobileHistory?'open':''}`} aria-label="历史对话">
        <button type="button" className="button primary full" disabled={!!busy} onClick={()=>void newConversation()}><Plus size={17}/> {busy==='create'?'正在新建…':'新建对话'}</button>
        <div className="chat-history-head"><h2>历史对话</h2><button type="button" className="icon-button" onClick={refresh} title="刷新历史" aria-label="刷新历史"><RefreshCw size={16}/></button></div>
        {historyProblem&&<p className="error-text" role="alert">{historyProblem}</p>}
        {loading&&!items.length?<p className="muted">正在加载历史…</p>:!items.length?<p className="muted">还没有保存的对话。</p>:<ul>{items.map(item=><li key={item.id}><button type="button" disabled={!!busy} className={`chat-history-item ${selected===item.id?'active':''}`} aria-current={selected===item.id?'page':undefined} onClick={()=>choose(item.id)}><MessageCircle size={15}/><span><strong>{item.title}</strong><small>{when(item.updated_at)}</small></span></button></li>)}</ul>}
        <p className="chat-history-note"><Shield size={14}/> 历史仅供当前登录账户查看。</p>
      </aside>
      <div className="chat-main">
        <div className="chat-thread-head"><div><div className="eyebrow">CONVERSATION</div><h2>{currentTitle}</h2></div>{selected&&<button type="button" className="icon-button" disabled={!!busy} onClick={()=>setDeleteId(selected)} title="删除当前对话" aria-label="删除当前对话"><Trash2 size={17}/></button>}</div>
        <div className="chat-feed" ref={feed} onScroll={()=>{const box=feed.current;if(box)scrollNext.current=box.scrollHeight-box.scrollTop-box.clientHeight<80;}}>
          {reading&&!display&&<p className="chat-center muted" role="status">正在读取对话…</p>}
          {detailProblem&&<p className="banner error" role="alert">{detailProblem} <button type="button" className="button outline small-button" onClick={refresh}>重新读取</button></p>}
          {noMessages&&<div className="chat-welcome"><div className="chat-welcome-icon"><History size={25}/></div><h3>暂无已保存的消息</h3><p>上方的新对话不会自动加入历史记录。</p></div>}
          {messages.map(message=><article className={`chat-message ${message.role}`} key={message.id} aria-label={message.role==='user'?'我的消息':'AI 回复'}><div className="chat-message-meta">{message.role==='assistant'?<Bot size={17}/>:<MessageCircle size={15}/>} <strong>{message.role==='user'?'你':'AI 回复'}</strong><span>{when(message.created_at)}</span>{message.provider&&<span>{chatProviderLabel[message.provider]}</span>}</div>{message.role==='assistant'?<ChatContent text={message.text}/>:<p className="chat-user-text">{message.text}</p>}{message.role==='user'&&message.status&&<><CompletionState message={message}/>{typeof message.spent_points==='number'&&message.status==='SUCCEEDED'&&<small className="chat-cost">本次使用 {points(message.spent_points)}</small>}</>}</article>)}
        </div>
        <section className="chat-composer" aria-label="对话历史状态">
          {notice&&<div className={`banner ${notice.type==='error'?'error':'info'}`} role={notice.type==='error'?'alert':'status'}>{notice.text}</div>}
          <p className="chat-policy">历史只用于查阅，不会发送给本页所选的新模型。</p>
        </section>
      </div>
    </div>
    <dialog className="modal chat-delete" ref={deleteDialog} onCancel={event=>{event.preventDefault();if(!busy)setDeleteId(null);}} aria-labelledby="chat-delete-title"><div className="modal-top"><div className="app-icon"><Trash2 size={20}/></div><button type="button" className="icon-button" disabled={!!busy} aria-label="关闭删除确认" onClick={()=>setDeleteId(null)}><X size={18}/></button></div><h2 id="chat-delete-title">删除这段对话？</h2><p>此操作移除此账户中的对话和消息，不会撤销已提交的运行、清空账本或恢复当日额度。</p><div className="chat-delete-actions"><button type="button" className="button outline" autoFocus disabled={!!busy} onClick={()=>setDeleteId(null)}>取消</button><button type="button" className="button danger" disabled={!!busy} onClick={()=>void deleteCurrent()}><Trash2 size={15}/> {busy==='delete'?'正在删除…':'确认删除'}</button></div></dialog>
  </section>;
}

function ByokChat(){
  const [draft,setDraft]=useState('');
  const [pairs,setPairs]=useState<{question:string;answer:string;model:string;tokens?:number}[]>([]);
  const picker=useModelRunSelector(true),action=useModelDispatch('chat');
  const messages=buildChatModelTurns(draft,pairs);
  const consentKey=picker.reference&&messages.length?JSON.stringify([picker.reference,messages]):'';
  const consent=useModelConsent(consentKey);
  const blocked=action.busy||!!action.unknownKey;
  const send=async()=>{
    if(blocked||!picker.model||!messages.length||!consent.claim())return;
    const model=picker.model.model,question=messages[messages.length-1].content;
    const result=await action.submit(picker,messages,true);
    if(!result)return;
    setPairs(previous=>[...previous,{question,answer:result.text,model,...(result.usage?{tokens:result.usage.total_tokens}:{})}].slice(-32));setDraft('');
  };
  const update=(value:string)=>{setDraft(value);consent.change(false);};
  const bytes=chatTextBytes(draft);
  return <section className="panel chat-composer" aria-label="本页个人模型对话">
    <div className="panel-head"><h2><Sparkles size={17}/> 本页对话</h2><span className="pill">不保存文字</span></div>
    <p className="chat-policy">离开此页会清除本页对话。每次发送前可核对本轮问题和最多四组完整对话；更换模型也会发送所列上下文。请勿输入私人或保密信息。</p>
    {!!pairs.length&&<div className="chat-feed" aria-live="polite">{pairs.map((pair,i)=><div key={i}>
      <article className="chat-message user"><div className="chat-message-meta"><MessageCircle size={15}/> 你</div><p className="chat-user-text">{pair.question}</p></article>
      <article className="chat-message assistant"><div className="chat-message-meta"><Bot size={17}/> {pair.model} · AetherHub 扣点 0{pair.tokens!==undefined?` · 供应商报告 ${pair.tokens} token`:''}</div><ChatContent text={pair.answer}/></article>
    </div>)}</div>}
    <ModelRunSelector picker={picker} className="chat-model" disabled={blocked} onChange={()=>consent.change(false)}/>
    {picker.ready&&!pairs.length&&<div className="chat-suggestions">{suggestions.map(suggestion=><button type="button" disabled={blocked} key={suggestion.label} onClick={()=>update(suggestion.text)}>{suggestion.label}<ArrowRight size={14}/></button>)}</div>}
    <div className="chat-compose-field"><label htmlFor="chat-byok-prompt">你的问题</label><textarea id="chat-byok-prompt" rows={3} maxLength={chatTextLimit} value={draft} onChange={event=>update(event.target.value)} disabled={blocked}/>
      <small className={bytes>chatTextLimit?'error-text':'muted'}>{bytes}/{chatTextLimit} UTF-8 字节</small>
    </div>
    <ModelRequestConsent picker={picker} messages={messages} checked={consent.checked} onChange={consent.change} disabled={blocked}/>
    <button type="button" className="button primary" disabled={!picker.ready||!consent.checked||blocked} onClick={()=>void send()}><Send size={16}/> {action.busy?'正在等待模型回执…':picker.ready?'确认并发送':'发送暂不可用'}</button>
    <ModelRequestReceipt action={action}/>
  </section>;
}
