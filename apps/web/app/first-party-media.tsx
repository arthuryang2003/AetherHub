'use client';

import {AudioLines,CircleStop,Link2,MicOff,Radio,Volume2} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';
import {api,body,errorText,esc,publicBearerMode} from './api-client';
import {validateTrialIce} from './live-trial-ice';

const negotiatedOnce=new Set<string>();
type Phase='idle'|'negotiating'|'connected'|'failed';
type PeerData={pc:RTCPeerConnection;stream:MediaStream;abort:AbortController;timer?:ReturnType<typeof setTimeout>};

function waitForIce(pc:RTCPeerConnection,signal:AbortSignal):Promise<void>{
  if(pc.iceGatheringState==='complete')return Promise.resolve();
  return new Promise((resolve,reject)=>{
    const timer=setTimeout(()=>finish(new Error('浏览器收集 ICE 候选超时。')),6500);
    const check=()=>{if(pc.iceGatheringState==='complete')finish();};
    const cancel=()=>finish(new DOMException('RTC closed','AbortError'));
    const finish=(error?:Error)=>{clearTimeout(timer);pc.removeEventListener('icegatheringstatechange',check);signal.removeEventListener('abort',cancel);if(error)reject(error);else resolve();};
    pc.addEventListener('icegatheringstatechange',check);signal.addEventListener('abort',cancel,{once:true});
    if(signal.aborted)cancel();else check();
  });
}

export function FirstPartyMedia({runId,active,resumeBlocked,initialText}:{runId?:string;active:boolean;resumeBlocked:boolean;initialText:string}){
  const video=useRef<HTMLVideoElement>(null);
  const current=useRef<PeerData|null>(null);
  const connecting=useRef<AbortController|null>(null);
  const offerSent=useRef(false);
  const commandBusy=useRef(false);
  const [phase,setPhase]=useState<Phase>('idle');
  const [text,setText]=useState(initialText);
  const [problem,setProblem]=useState('');
  const [status,setStatus]=useState('尚未连接真实音视频。');
  const [videoFrame,setVideoFrame]=useState(false);
  const [audioTrack,setAudioTrack]=useState(false);
  const [unmuted,setUnmuted]=useState(false);
  const [command,setCommand]=useState('');
  const close=()=>{
    const peer=current.current;current.current=null;
    connecting.current?.abort();connecting.current=null;
    if(peer){peer.abort.abort();clearTimeout(peer.timer);peer.pc.ontrack=null;peer.pc.onconnectionstatechange=null;peer.pc.close();peer.stream.getTracks().forEach(track=>track.stop());}
    if(video.current){video.current.pause();video.current.srcObject=null;video.current.muted=true;}
  };
  useEffect(()=>{offerSent.current=Boolean(runId&&negotiatedOnce.has(runId));setPhase('idle');setProblem('');setStatus(offerSent.current?'本页已发送过此任务的信令；不重复连接，请查看或停止原任务。':'尚未连接真实音视频。');setVideoFrame(false);setAudioTrack(false);setUnmuted(false);return close;},[runId]);
  useEffect(()=>{
    if(active)return;
    close();setPhase('idle');setVideoFrame(false);setAudioTrack(false);setUnmuted(false);
  },[active]);
  const fail=(reason:string)=>{close();setPhase('failed');setVideoFrame(false);setAudioTrack(false);setUnmuted(false);setStatus('真实媒体未连接。没有切换到本地演示。');setProblem(reason);};
  const connect=async()=>{
    if(!active||!runId||resumeBlocked||offerSent.current||current.current||connecting.current)return;
    if(!window.RTCPeerConnection||!window.MediaStream){setProblem('此浏览器不支持 WebRTC。');return;}
    setProblem('');setVideoFrame(false);setAudioTrack(false);setUnmuted(false);setPhase('negotiating');setStatus('正在准备浏览器与真实引擎的信令。');
    let peer:PeerData|undefined;
    const setup=new AbortController();connecting.current=setup;
    try{
      // Require explicit authorized ICE config. Public receive-only trials use
      // relay over TLS, never camera/microphone or an arbitrary browser URL.
      const ice=await api<{ice_servers?:unknown;ice_transport_policy?:unknown}>(`/runs/${esc(runId)}/media/ice`,{signal:setup.signal});
      if(setup.signal.aborted)return;
      const cfg=validateTrialIce(ice,publicBearerMode);
      if(!cfg)throw new Error('未取得经授权且符合当前连接策略的媒体中继配置。');
      const pc=new RTCPeerConnection(cfg);
      peer={pc,stream:new MediaStream(),abort:new AbortController()};current.current=peer;
      const item=peer;
      if(video.current){video.current.srcObject=item.stream;video.current.muted=true;}
      pc.addTransceiver('audio',{direction:'recvonly'});pc.addTransceiver('video',{direction:'recvonly'});
      pc.ontrack=({track})=>{
        if(current.current!==item){track.stop();return;}
        if(!item.stream.getTracks().some(existing=>existing.id===track.id))item.stream.addTrack(track);
        if(track.kind==='audio')setAudioTrack(true);
        void video.current?.play().catch(()=>{});
      };
      pc.onconnectionstatechange=()=>{
        if(current.current!==item)return;
        if(pc.connectionState==='connected'){setPhase('connected');setStatus('已建立连接，等待真实画面及音轨。');}
        if(['failed','disconnected','closed'].includes(pc.connectionState))fail('浏览器连接已关闭。请通过平台结束任务并等待释放回执；不会自行重新协商。');
      };
      await pc.setLocalDescription(await pc.createOffer());await waitForIce(pc,item.abort.signal);
      if(current.current!==item)return;
      const offer=pc.localDescription;
      if(offer?.type!=='offer'||!offer.sdp||offer.sdp.length>300000)throw new Error('浏览器未创建有效的媒体信令。');
      offerSent.current=true;negotiatedOnce.add(runId);
      if(negotiatedOnce.size>256){const oldest=negotiatedOnce.values().next().value;if(oldest)negotiatedOnce.delete(oldest);}
      const answer=await api<{type?:string;sdp?:string}>(`/runs/${esc(runId)}/media/offer`,{...body({type:'offer',sdp:offer.sdp}),signal:item.abort.signal});
      if(current.current!==item)return;
      if(answer.type!=='answer'||typeof answer.sdp!=='string'||!answer.sdp.startsWith('v=0')||answer.sdp.length>300000)throw new Error('引擎未返回有效媒体应答。');
      await pc.setRemoteDescription({type:'answer',sdp:answer.sdp});
      if(current.current!==item)return;
      if(pc.connectionState!=='connected')setStatus('已收到真实引擎应答，正在等待媒体连接。');
      item.timer=setTimeout(()=>{if(current.current===item&&pc.connectionState!=='connected')fail('真实引擎媒体连接超时。请使用平台紧急停止；释放状态由平台核对。');},12000);
    }catch(error){
      if(setup.signal.aborted||(peer&&current.current!==peer))return;
      fail(offerSent.current?'真实信令失败，远端释放尚未确认。请使用平台紧急停止，不要重新发起试用。':errorText(error));
    } finally {if(connecting.current===setup)connecting.current=null;}
  };
  const send=async(kind:'speak'|'interrupt')=>{
    const peer=current.current;
    if(!active||!runId||phase!=='connected'||!peer||commandBusy.current||(kind==='speak'&&!text.trim()))return;
    commandBusy.current=true;setCommand(kind);setProblem('');
    try{
      await api(`/runs/${esc(runId)}/media/${kind}`,{...body(kind==='speak'?{text:text.trim()}:{}),signal:peer.abort.signal});
      if(current.current===peer)setStatus(kind==='speak'?'真实引擎已受理播报。音频是否到达以实际播放为准。':'真实引擎已受理打断；当前任务仍在运行，可再次播报。');
    }catch(error){if(current.current===peer)setProblem(errorText(error));}
    finally{commandBusy.current=false;setCommand('');}
  };
  const toggleAudio=async()=>{
    const node=video.current;if(!node||!audioTrack)return;
    try{node.muted=unmuted;await node.play();setUnmuted(!unmuted);}
    catch{node.muted=true;setUnmuted(false);setProblem('浏览器未允许音频播放，可再次点击播放。');}
  };
  const canConnect=active&&!resumeBlocked&&!offerSent.current&&phase!=='connected'&&phase!=='negotiating';
  return <section className="real-media" aria-label="第一方真实 LiveTalking WebRTC">
    <div className="real-media-stage"><video ref={video} playsInline muted aria-label="收到的真实 WebRTC 视频" onLoadedData={()=>{if((video.current?.videoWidth||0)>0)setVideoFrame(true);}}/>{!videoFrame&&<div className="real-media-await"><Radio size={29}/><p>尚未收到真实视频画面</p></div>}</div>
    <p className="muted" role="status">{resumeBlocked?'历史任务尚不支持接管媒体信令，可查看进度或请求停止。':active?status:'须等已授权任务达到运行状态再连接。'} {videoFrame?'・已收到真实画面':''} {audioTrack?'・已协商远端音轨，声音以实际播放为准':''}</p>
    {problem&&<p className="error-text" role="alert">{problem}</p>}
    <div className="real-media-actions"><button className="button primary" disabled={!canConnect} onClick={()=>void connect()}><Link2 size={16}/> 连接真实音视频</button><button className="button outline" disabled={!audioTrack||phase!=='connected'} onClick={()=>void toggleAudio()}><Volume2 size={16}/> {unmuted?'静音':'开启远端声音'}</button></div>
    <label htmlFor="real-media-speech">提交给真实引擎的播报文本</label><textarea id="real-media-speech" rows={3} value={text} maxLength={3000} onChange={e=>setText(e.target.value)} disabled={!active}/>
    <div className="real-media-actions"><button className="button outline" disabled={phase!=='connected'||Boolean(command)||!text.trim()} onClick={()=>void send('speak')}><AudioLines size={16}/> 播报／再播</button><button className="button outline" disabled={phase!=='connected'||Boolean(command)} onClick={()=>void send('interrupt')}><CircleStop size={16}/> 打断发言</button></div>
    <p className="muted real-media-note"><MicOff size={16}/> 仅接收音视频；不访问麦克风或摄像头。打断不等于停机，请使用平台紧急停止结束任务。</p>
  </section>;
}
