'use client';

import {AudioLines,CircleStop,Link2,Monitor,Volume2} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import {api,apiResponse,body,errorText,esc,STATUS_TEXT,Status} from './api-client';
import {decodeLiveRecord,mediaBytes,mediaLimits,ndjsonFramer,pcmSamples,resetDecision,terminalLiveState,validateLiveJPEG} from './live-stream-protocol';
import type {LiveRecord} from './live-stream-protocol';

type PendingCommand={kind:'speak'|'interrupt';after:number;ack:Promise<number|null>;settle:(value:number|null)=>void;timer:ReturnType<typeof setTimeout>};
type Playback={abort:AbortController;audio:AudioContext;volume:GainNode;sources:Set<AudioBufferSourceNode>;frames:Map<ReturnType<typeof setTimeout>,ImageBitmap>;timeline:number;generation:number;seen:number;accept:number|null;seq:number;total:number;terminalFlush:boolean;activityTimer?:ReturnType<typeof setTimeout>;openTimer?:ReturnType<typeof setTimeout>;pending?:PendingCommand};

export function FirstPartyLiveStream({runId,runStatus,active,resumeBlocked,initialText}:{runId?:string;runStatus?:Status;active:boolean;resumeBlocked:boolean;initialText:string}){
  const canvas=useRef<HTMLCanvasElement>(null);
  const current=useRef<Playback|null>(null);
  const used=useRef(false);
  const [stage,setStage]=useState<'idle'|'connecting'|'open'|'closed'>('idle');
  const [status,setStatus]=useState('等待接入真实媒体。');
  const [problem,setProblem]=useState('');
  const [engineReady,setEngineReady]=useState(false);
  const [gotFrame,setGotFrame]=useState(false);
  const [gotAudio,setGotAudio]=useState(false);
  const [muted,setMuted]=useState(false);
  const [command,setCommand]=useState('');
  const [text,setText]=useState(()=>Array.from(initialText).slice(0,120).join(''));
  const width=mediaLimits.width,height=mediaLimits.height;
  const flush=(p:Playback)=>{
    p.generation++;p.timeline=0;p.accept=null;p.seq=0;
    for(const source of p.sources){try{source.stop();}catch{}source.disconnect();}
    p.sources.clear();
    for(const [timer,image] of p.frames){clearTimeout(timer);image.close();}
    p.frames.clear();
    canvas.current?.getContext('2d')?.clearRect(0,0,width,height);
  };
  const close=()=>{
    const p=current.current;if(!p)return;
    current.current=null;p.abort.abort();if(p.openTimer)clearTimeout(p.openTimer);if(p.activityTimer)clearTimeout(p.activityTimer);
    if(p.pending){p.pending.settle(null);clearTimeout(p.pending.timer);p.pending=undefined;}
    flush(p);void p.audio.close().catch(()=>{});
  };
  useEffect(()=>{used.current=false;setStage('idle');setEngineReady(false);setStatus('等待接入真实媒体。');setProblem('');setGotFrame(false);setGotAudio(false);setMuted(false);setCommand('');return close;},[runId]);
  useEffect(()=>{if(!active){close();setEngineReady(false);setGotFrame(false);setGotAudio(false);setCommand('');if(used.current)setStage('closed');}},[active]);
  const fail=(message:string)=>{close();setEngineReady(false);setStage('closed');setGotFrame(false);setGotAudio(false);setCommand('');setProblem(message);};
  const handle=async(p:Playback,event:LiveRecord)=>{
    if(current.current!==p)return;
    if(p.activityTimer)clearTimeout(p.activityTimer);
    p.activityTimer=setTimeout(()=>{if(current.current===p)fail('平台媒体流已超时。没有自动重连；请核对任务状态。');},7000);
    if(event.type==='state'){
      if(terminalLiveState(event.status)){
        close();setEngineReady(false);setStage('closed');setGotFrame(false);setGotAudio(false);setCommand('');setStatus('平台已结束媒体传输；资源释放以任务回执为准。');
      }else if(event.status==='RUNNING'&&!p.terminalFlush){
        setEngineReady(true);
      }
      return;
    }
    if(p.terminalFlush){if(event.type==='reset'&&event.utterance===0)return;throw new Error('已清空的终止流不再接受媒体。');}
    if(event.type==='reset'){
      const decision=resetDecision(p.seen,event.utterance);
      if(decision==='stale')throw new Error('收到倒退的媒体代次，已停止播放。');
      const pending=p.pending;
      if(decision==='duplicate')return;
      if(decision==='terminal'){
        p.terminalFlush=true;flush(p);setEngineReady(false);setGotFrame(false);setGotAudio(false);setStatus('已清除本地播放队列；等待平台状态。');
        if(pending){pending.settle(null);clearTimeout(pending.timer);p.pending=undefined;setCommand('');}
        return;
      }
      p.seen=event.utterance;flush(p);setGotFrame(false);setGotAudio(false);
      if(pending&&event.utterance>pending.after){
        const approved=await pending.ack;
        if(current.current!==p)return;
        if(approved!==event.utterance){fail('命令未获得一致确认，已结束本地媒体。请查看运行状态，不要自动提交上一条命令。');return;}
        clearTimeout(pending.timer);p.pending=undefined;setCommand('');
        if(pending.kind==='speak'){p.accept=approved;setStatus('命令已确认；等待实际帧和音频。');}
        else setStatus('已清除上一条播报的排队音频和画面；可以再播。');
      } else if(!pending){
        if(p.openTimer)clearTimeout(p.openTimer);
        setStage('open');setStatus('已接入同源流媒体。执行器就绪后即可播报。');
      }
      return;
    }
    if(event.type==='end'){
      if(event.utterance===p.accept)setStatus('引擎已结束本次生成；可以再播，任务仍受平台时限约束。');
      return;
    }
    if(event.type!=='media')return;
    if(++p.total>mediaLimits.maxChunks)throw new Error('媒体超过验收任务的帧数上限。');
    if(p.pending||event.utterance!==p.accept)return;
    if(event.seq!==p.seq+1)throw new Error('媒体帧不连续，已停止以避免音画错配。');
    const jpg=mediaBytes(event.jpeg,mediaLimits.jpegBytes);
    if(!validateLiveJPEG(jpg))throw new Error('引擎 JPEG 尺寸或格式不符合约定。');
    const pcm=pcmSamples(mediaBytes(event.pcm,mediaLimits.pcmBytes,true));
    const generation=p.generation;
    const bitmap=await createImageBitmap(new Blob([jpg],{type:'image/jpeg'}));
    if(current.current!==p||p.generation!==generation||p.accept!==event.utterance){bitmap.close();return;}
    if(bitmap.width!==width||bitmap.height!==height){bitmap.close();throw new Error('解码画面尺寸无效。');}
    if(p.audio.state!=='running'){bitmap.close();throw new Error('浏览器未允许声音播放，请停止并检查音频设置。');}
    const start=Math.max(p.audio.currentTime+.035,p.timeline);
    if(start-p.audio.currentTime>1.1||p.frames.size>11){bitmap.close();throw new Error('媒体积压超过实时播放上限，已停止以避免延迟播报。');}
    const buffer=p.audio.createBuffer(1,pcm.length,mediaLimits.rate);buffer.copyToChannel(pcm,0);
    const source=p.audio.createBufferSource();source.buffer=buffer;source.connect(p.volume);p.sources.add(source);
    source.onended=()=>{source.disconnect();p.sources.delete(source);};source.start(start);
    p.timeline=start+buffer.duration;p.seq=event.seq;
    const frame=setTimeout(()=>{
      p.frames.delete(frame);
      if(current.current===p&&p.generation===generation){const ctx=canvas.current?.getContext('2d');if(ctx){ctx.drawImage(bitmap,0,0);setGotFrame(true);}setGotAudio(true);}
      bitmap.close();
    },Math.max(0,(start-p.audio.currentTime)*1000));
    p.frames.set(frame,bitmap);
  };
  const connect=async()=>{
    if(!active||!runId||resumeBlocked||used.current||current.current)return;
    if(!window.AudioContext||!window.createImageBitmap){setProblem('此浏览器不支持要求的画面解码与音频播放。');return;}
    let p:Playback|undefined;
    setProblem('');setStatus('正在验证浏览器音频并接入平台流媒体。');setStage('connecting');setGotAudio(false);setGotFrame(false);
    try{
      const audio=new AudioContext();const volume=audio.createGain();volume.gain.value=muted?0:.8;volume.connect(audio.destination);
      p={abort:new AbortController(),audio,volume,sources:new Set(),frames:new Map(),timeline:0,generation:0,seen:-1,accept:null,seq:0,total:0,terminalFlush:false};current.current=p;
      const opening=p;
      p.openTimer=setTimeout(()=>{if(current.current===opening)fail('连接或音频启动超时。请查看任务状态，必要时使用平台紧急停止。');},8000);
      await audio.resume();if(current.current!==p)return;
      used.current=true;
      const response=await apiResponse(`/live-trial/${esc(runId)}/stream`,{signal:p.abort.signal,redirect:'error',mode:'same-origin',headers:{Accept:'application/x-ndjson'}});
      if(!response.ok||!response.body||!response.headers.get('content-type')?.includes('application/x-ndjson')){await response.body?.cancel();throw new Error('平台未开启真实媒体流，或此任务已结束。没有切换到模拟。');}
      const reader=response.body.getReader();const decoder=new TextDecoder('utf-8',{fatal:true});const frame=ndjsonFramer();
      try{
        while(current.current===p){const {done,value}=await reader.read();if(done)break;for(const line of frame(decoder.decode(value,{stream:true}))){if(current.current!==p)break;await handle(p,decodeLiveRecord(line));}}
      }finally{await reader.cancel().catch(()=>{});}
      if(current.current===p){close();setEngineReady(false);setStage('closed');setGotFrame(false);setGotAudio(false);setCommand('');setStatus('流媒体已结束。没有自动重连；请查看平台停止和释放状态。');}
    }catch(error){if(!p||current.current===p)fail(errorText(error));}
  };
  const send=(kind:'speak'|'interrupt')=>{
    const p=current.current;const value=text.trim();
    if(!active||!runId||!p||!engineReady||stage!=='open'||p.pending||(kind==='speak'&&(!value||Array.from(value).length>120)))return;
    flush(p);setGotFrame(false);setGotAudio(false);setCommand(kind);setProblem('');setStatus('本地队列已清除，等待服务端确认命令。');
    let settle!:(value:number|null)=>void;const ack=new Promise<number|null>(done=>{settle=done;});
    const pending:PendingCommand={kind,after:p.seen,ack,settle,timer:setTimeout(()=>{if(current.current===p&&p.pending===pending)fail('命令确认超时，已结束媒体。不要重发或发起另一场试用。');},6000)};
    p.pending=pending;
    void api<{utterance:number}>(`/live-trial/${esc(runId)}/${kind}`,{...body(kind==='speak'?{text:value}:{}),signal:p.abort.signal,headers:{'Idempotency-Key':crypto.randomUUID()}}).then(result=>{
      if(current.current!==p||p.pending!==pending)return;
      if(!Number.isSafeInteger(result.utterance)||result.utterance<=pending.after){fail('服务端命令代次无效。');return;}
      settle(result.utterance);
    }).catch(error=>{if(current.current===p)fail(`命令未确认：${errorText(error)} 不会自动重发。`);});
  };
  const toggle=()=>{const p=current.current;if(!p)return;const next=!muted;p.volume.gain.setValueAtTime(next?0:.8,p.audio.currentTime);setMuted(next);};
  return <section className="real-media" aria-label="第一方同源真实 LiveTalking 流媒体">
    <div className="real-media-stage"><canvas ref={canvas} width={width} height={height} aria-label="实际接收并解码的数字人画面"/>{!gotFrame&&<div className="real-media-await"><Monitor size={29}/><p>尚未显示真实渲染帧</p></div>}</div>
    <p className="muted" role="status">{resumeBlocked?'历史任务不重新接管媒体流，可查看进度或停止。':active?status:runStatus?`平台状态：${STATUS_TEXT[runStatus]}。本页未播放媒体。`:'确认媒体权限并启动试用后方可连接。'} {active&&stage==='open'&&engineReady?'・执行器已就绪':''} {gotFrame?'・已绘制真实帧':''} {gotAudio?muted?'・已收到音频（静音）':'・已提交收到的音频到本机扬声器':''}</p>
    {problem&&<p className="error-text" role="alert">{problem}</p>}
    <div className="real-media-actions"><button className="button primary" disabled={!active||resumeBlocked||stage==='connecting'||stage==='open'||used.current} onClick={()=>void connect()}><Link2 size={16}/> 连接真实流媒体</button><button className="button outline" disabled={!active||stage!=='open'} aria-pressed={muted} onClick={toggle}><Volume2 size={16}/> {muted?'取消静音':'静音'}</button></div>
    <label htmlFor="trial-live-speech">发给真实引擎的播报文本（最多 120 字）</label><textarea id="trial-live-speech" rows={3} value={text} onChange={e=>setText(Array.from(e.target.value).slice(0,120).join(''))} disabled={!active||!!command}/>
    <div className="real-media-actions"><button className="button outline" disabled={!active||!engineReady||stage!=='open'||!!command||!text.trim()} onClick={()=>send('speak')}><AudioLines size={16}/> 播报／再播</button><button className="button outline" disabled={!active||!engineReady||stage!=='open'||!!command} onClick={()=>send('interrupt')}><CircleStop size={16}/> 打断发言</button></div>
    <p className="muted real-media-note">原创形象与口型渲染；通过同源 HTTPS 流媒体播放，不是 WebRTC，也不录制。每个任务只接入一次；断开后不自动重连。结束任务请使用平台紧急停止。</p>
  </section>;
}
