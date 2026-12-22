'use client';

import {AudioLines,CircleStop,Link2,Monitor,Volume2} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import {errorText} from './api-client';
import {appSessionApi} from './app-session-client';
import type {AppSessionView} from './app-session-client';
import {appSessionTerminal,appSessionTextBytes,decodeAppSessionRecord,ownMediaLimits,ownPcmSamples,validAppSessionText} from './app-session-protocol';
import type {AppSessionMedia,AppSessionRecord} from './app-session-protocol';
import {mediaBytes,ndjsonFramer,validateLiveJPEG} from './live-stream-protocol';
import {ModelTextGenerator} from './model-run-selector';

const {canvasWidth:WIDTH,canvasHeight:HEIGHT}=ownMediaLimits;
type Pending={type:'speak'|'interrupt';after:number;ack:Promise<number|null>;settle:(value:number|null)=>void;timer:ReturnType<typeof setTimeout>};
type Playback={abort:AbortController;audio:AudioContext;gain:GainNode;sources:Set<AudioBufferSourceNode>;cursor:number;epoch:number;generation:number;accepted:number|null;seq:number;ready:boolean;pending?:Pending;openTimer?:ReturnType<typeof setTimeout>;idleTimer?:ReturnType<typeof setTimeout>};

export function OwnedMediaPlayer({session,canAttach,locallyStopped,initialScript,onStatus,onEnded}:{session:AppSessionView;canAttach:boolean;locallyStopped:boolean;initialScript:string;onStatus:(value:AppSessionView)=>void;onEnded:()=>void}){
  const canvas=useRef<HTMLCanvasElement>(null),current=useRef<Playback|null>(null),used=useRef(false);
  const callbacks=useRef({onStatus,onEnded});callbacks.current={onStatus,onEnded};
  const [stage,setStage]=useState<'idle'|'opening'|'attached'|'closed'>('idle');
  const [message,setMessage]=useState('连接后，等待节点进入就绪状态。');
  const [error,setError]=useState(''),[ready,setReady]=useState(false),[playing,setPlaying]=useState(false),[audibleQueued,setAudibleQueued]=useState(false),[muted,setMuted]=useState(false),[command,setCommand]=useState(false);
  const [text,setText]=useState(initialScript),[question,setQuestion]=useState(''),[draftNote,setDraftNote]=useState('');
  const available=canAttach&&!locallyStopped&&!appSessionTerminal(session.status);
  const flush=(p:Playback)=>{
    p.epoch++;p.cursor=0;p.accepted=null;p.seq=0;
    for(const source of p.sources){try{source.stop();}catch{/* audio source already ended */}source.disconnect();}
    p.sources.clear();
    canvas.current?.getContext('2d')?.clearRect(0,0,WIDTH,HEIGHT);
  };
  const close=()=>{
    const p=current.current;if(!p)return;
    current.current=null;p.abort.abort();clearTimeout(p.openTimer);clearTimeout(p.idleTimer);
    if(p.pending){clearTimeout(p.pending.timer);p.pending.settle(null);p.pending=undefined;}
    flush(p);void p.audio.close().catch(()=>{});
  };
  useEffect(()=>()=>close(),[]);
  useEffect(()=>{if(!available){close();setReady(false);setPlaying(false);setAudibleQueued(false);setCommand(false);if(used.current)setStage('closed');}},[available]);
  const finish=(notice:string,problem='')=>{
    close();setStage('closed');setReady(false);setPlaying(false);setAudibleQueued(false);setCommand(false);setMessage(notice);setError(problem);callbacks.current.onEnded();
  };
  const advance=async(p:Playback,generation:number)=>{
    if(generation<=p.generation)return;
    p.generation=generation;flush(p);setPlaying(false);setAudibleQueued(false);
    const waiting=p.pending;
    if(!waiting||waiting.after>=generation)return;
    const approved=await waiting.ack;if(current.current!==p)return;
    if(approved!==generation){finish('已停止浏览器播放。','节点命令和媒体代次不一致；不会重试或自动开启其他会话。');return;}
    clearTimeout(waiting.timer);p.pending=undefined;setCommand(false);
    if(waiting.type==='speak'){p.accepted=generation;setMessage('节点已接受播报；等待收到画面和语音。');}
    else setMessage('已打断并清除此页排队的旧音画。');
  };
  const playRecord=async(p:Playback,record:AppSessionMedia)=>{
    if(p.accepted!==record.generation||p.pending)return;
    if(!p.seq&&record.seq!==1||record.seq<=p.seq)throw new Error('节点媒体序号未递增，已停止播放。');
    p.seq=record.seq;
    if(record.type==='video'){
      const jpg=mediaBytes(record.data,ownMediaLimits.jpegBytes);
      if(!validateLiveJPEG(jpg))throw new Error('节点画面未通过 JPEG 尺寸检查。');
      const epoch=p.epoch, bitmap=await createImageBitmap(new Blob([jpg],{type:'image/jpeg'}));
      try{
        if(current.current!==p||p.epoch!==epoch||p.accepted!==record.generation)return;
        const context=canvas.current?.getContext('2d');
        if(!context||bitmap.width!==WIDTH||bitmap.height!==HEIGHT)throw new Error('浏览器无法正确显示节点画面。');
        context.drawImage(bitmap,0,0);setPlaying(true);
      }finally{bitmap.close();}
      return;
    }
    const pcm=ownPcmSamples(mediaBytes(record.data,ownMediaLimits.pcmBytes));
    if(p.audio.state!=='running')throw new Error('浏览器音频未运行。');
    const now=p.audio.currentTime,at=Math.max(now+.04,p.cursor);
    if(at-now>1.1||p.sources.size>=12)throw new Error('音频积压超过播放上限；已断开以避免延迟内容。');
    const buffer=p.audio.createBuffer(1,pcm.length,ownMediaLimits.sampleRate);buffer.copyToChannel(pcm,0);
    const source=p.audio.createBufferSource();source.buffer=buffer;source.connect(p.gain);p.sources.add(source);
    source.onended=()=>{source.disconnect();p.sources.delete(source);};source.start(at);p.cursor=at+buffer.duration;setAudibleQueued(true);
  };
  const handle=async(p:Playback,event:AppSessionRecord)=>{
    if(current.current!==p||event.generation<p.generation)return;
    clearTimeout(p.openTimer);clearTimeout(p.idleTimer);
    p.idleTimer=setTimeout(()=>{if(current.current===p)finish('节点媒体连接已关闭。','未收到更新；不自动重连，请查看平台会话状态。');},8500);
    if(event.type==='state'&&appSessionTerminal(event.status)){finish('平台已关闭会话媒体。');return;}
    await advance(p,event.generation);if(current.current!==p)return;
    if(event.type==='state'){
      if(event.status==='READY'){if(!p.ready){p.ready=true;setMessage('自有节点已就绪。输入台词，再点击播报。');}setReady(true);setStage('attached');}
      else{p.ready=false;setStage('attached');setReady(false);setMessage('浏览器已连接，正在等待自有节点准备 CUDA 与语音。');}
      return;
    }
    await playRecord(p,event);
  };
  const attach=async()=>{
    if(!available||used.current||current.current)return;
    if(!window.AudioContext||!window.createImageBitmap){setError('此浏览器缺少真实媒体所需的 Canvas 解码或 WebAudio。');return;}
    let p:Playback|undefined;
    setError('');setStage('opening');setMessage('正在初始化本机浏览器音频并接入节点媒体。');
    try{
      const audio=new AudioContext(),gain=audio.createGain();gain.gain.value=muted?0:.8;gain.connect(audio.destination);
      const now:Playback={abort:new AbortController(),audio,gain,sources:new Set(),cursor:0,epoch:0,generation:0,accepted:null,seq:0,ready:false};
      p=now;current.current=now;
      now.openTimer=setTimeout(()=>{if(current.current===now)finish('已停止等待连接。','没有收到初始媒体状态；请核对会话或停止。');},12000);
      await audio.resume();if(current.current!==now)return;
      used.current=true;
      const response=await appSessionApi.stream(session.id,now.abort.signal);
      if(!response.ok||!response.body||!response.headers.get('content-type')?.includes('application/x-ndjson')){await response.body?.cancel().catch(()=>{});throw new Error('节点媒体流不可接入。不会连接其他设备或切换模拟。');}
      const reader=response.body.getReader(),decoder=new TextDecoder('utf-8',{fatal:true}),lines=ndjsonFramer(ownMediaLimits.lineChars);
      try{while(current.current===now){const part=await reader.read();if(part.done)break;for(const line of lines(decoder.decode(part.value,{stream:true}))){if(current.current!==now)break;await handle(now,decodeAppSessionRecord(line));}}}
      finally{await reader.cancel().catch(()=>{});}
      if(current.current===now)finish('媒体流已关闭。请核对平台停止状态。');
    }catch(problem){if(!p||current.current===p)finish('不能继续播放节点媒体。',errorText(problem));}
  };
  const send=(kind:'speak'|'interrupt')=>{
    const p=current.current,value=text;if(!available||!ready||!p?.ready||p.pending||kind==='speak'&&!validAppSessionText(value))return;
    flush(p);setPlaying(false);setAudibleQueued(false);setCommand(true);setError('');setMessage('已清除本地队列，等待自有节点会话的命令确认。');
    let settle!:(value:number|null)=>void;const ack=new Promise<number|null>(resolve=>{settle=resolve;});
    const pending:Pending={type:kind,after:p.generation,ack,settle,timer:setTimeout(()=>{if(current.current===p&&p.pending===pending)finish('命令未确认，浏览器已断开。','不会自动重发。请查看会话状态。');},7000)};
    p.pending=pending;
    void appSessionApi.control(session.id,kind,value,p.abort.signal).then(view=>{
      if(current.current!==p||p.pending!==pending)return;
      if(view.id!==session.id||view.status!=='READY'||!Number.isSafeInteger(view.generation)||view.generation<=pending.after){finish('已终止媒体播放。','收到不可确认的命令回执。');return;}
      settle(view.generation);callbacks.current.onStatus(view);
    }).catch(problem=>{if(current.current===p)finish('没有继续播放旧音画。',`${errorText(problem)} 不会自动重发。`);});
  };
  const toggleMute=()=>{const p=current.current;if(!p)return;p.gain.gain.setValueAtTime(muted ? .8 : 0,p.audio.currentTime);setMuted(!muted);};
  const bytes=appSessionTextBytes(text),codePoints=Array.from(text).length,valid=validAppSessionText(text);
  return <section className="real-media" aria-label="从自有节点实际接收的音视频">
    <div className="real-media-stage"><canvas ref={canvas} width={WIDTH} height={HEIGHT} aria-label="已解码的原创节点画面"/>{!playing&&<div className="real-media-await"><Monitor size={29}/><p>还没有可显示的节点画面</p></div>}</div>
    <p className="muted" role="status">{!canAttach?'这是历史或其他页面的会话；可核对或停止，不重复连接媒体。':message}{ready?' · 节点就绪':''}{playing?' · 已解码并绘制节点画面':''}{audibleQueued?muted?' · 已提交节点语音（静音）':' · 已解码并提交节点语音':''}</p>
    {error&&<p className="error-text" role="alert">{error}</p>}
    <div className="real-media-actions"><button type="button" className="button primary" disabled={!available||stage==='opening'||stage==='attached'||used.current} onClick={()=>void attach()}><Link2 size={16}/> {stage==='attached'?'媒体已连接':'连接节点媒体'}</button><button type="button" className="button outline" disabled={!available||stage!=='attached'} aria-pressed={muted} onClick={toggleMute}><Volume2 size={16}/> {muted?'取消静音':'静音'}</button></div>
    {available&&<details><summary>可选：用模型生成这次的台词</summary>
      <p className="muted">这里选择的模型只生成文字。它不会接触你的节点，也不会替你播报。</p>
      <label htmlFor="own-live-question">给模型的问题或台词要求</label><textarea id="own-live-question" rows={2} maxLength={4000} value={question} onChange={event=>setQuestion(event.target.value)}/>
      <ModelTextGenerator purpose="livetalking_text" prompt={question} title="选择模型并生成台词" onUse={value=>{setText(value);setDraftNote(validAppSessionText(value)?'已填入台词。请检查后点击播报。':'完整回答已填入，未截断。请编辑为单行并缩短至限制，再点击播报。');}}/>
    </details>}
    <label htmlFor="own-live-speech">合成播报台词（最多 120 字、600 字节）</label><textarea id="own-live-speech" value={text} rows={3} maxLength={16384} onChange={event=>{setText(event.target.value);setDraftNote('');}} disabled={!available||command}/><small className={text&&!valid?'error-text':'muted'}>{codePoints}/{ownMediaLimits.textCodePoints} 字符 · {bytes}/{ownMediaLimits.textBytes} 字节。请使用单行台词，不含控制字符。</small>
    {draftNote&&<p role="status" className="muted">{draftNote}</p>}
    <div className="real-media-actions"><button type="button" className="button outline" disabled={!available||!ready||command||!valid} onClick={()=>send('speak')}><AudioLines size={16}/> 播报／再播</button><button type="button" className="button outline" disabled={!available||!ready||command} onClick={()=>send('interrupt')}><CircleStop size={16}/> 打断</button></div>
    <p className="muted">原创 CUDA 画面和合成语音经同源 HTTPS 播放，不录制、不公开推流。每个会话只允许连接一次。</p>
  </section>;
}
