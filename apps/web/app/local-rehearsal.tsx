'use client';

import {AudioLines,Captions,Music2,ShieldCheck,Square,Volume2} from 'lucide-react';
import {useEffect,useRef,useState} from 'react';

const bars=[10,22,15,32,45,26,36,21,33,13,26,44,33,18,22,10];

function RehearsalAvatar(){
  return <svg className="rehearsal-avatar" viewBox="0 0 260 248" role="img" aria-label="原创插画：绿色发饰的虚拟试播主持人">
    <g className="avatar-host"><path d="M25 244c4-51 40-85 81-89h52c43 4 77 37 81 89z" fill="#334c4a"/><path d="M87 178l27-21h31l28 21-20 66h-44z" fill="#eac985"/><path d="M104 150v28q25 22 51 0v-28z" fill="#c58367"/><path d="M64 98c-4-56 21-84 64-85 51 0 73 38 72 90l-9 45-21 22-80-7-24-35z" fill="#1b3435"/><path d="M79 93q2-53 50-56 51 2 56 60l-5 32c-7 27-33 42-50 42-22 0-45-18-50-42z" fill="#e0a88b"/><path d="M78 104q-5-47 17-62c18-13 43-15 64-8 24 8 36 37 31 65-9-7-17-22-25-42-19 21-40 28-70 26l-11 23z" fill="#2e4b46"/><path d="m167 55 18-9 5 11-17 9z" fill="#d6f98b"/><path d="M100 102q10-6 18 0m25 0q9-6 17 0" fill="none" stroke="#494447" strokeWidth="3" strokeLinecap="round"/><g className="avatar-eyes" fill="#2c3037"><ellipse cx="110" cy="114" rx="4.5" ry="5.5"/><ellipse cx="152" cy="114" rx="4.5" ry="5.5"/></g><path d="M131 114l-3 11 6 1" fill="none" stroke="#ad6e60" strokeWidth="2" strokeLinecap="round"/><ellipse className="avatar-mouth" cx="132" cy="141" rx="10" ry="4" fill="#923f49"/><path d="M173 121c6 0 9 5 7 10s-5 7-9 5m-90-15c-6 0-9 5-7 10s5 7 9 5" fill="#d4967d"/><path d="m87 180-19 18 27 46m78-64 19 18-25 46" fill="none" stroke="#63877c" strokeWidth="4" strokeLinecap="round"/><circle cx="190" cy="207" r="8" fill="#d6f98b"/></g>
  </svg>;
}

export function LocalRehearsal({example}:{example:string}){
  const [script,setScript]=useState(example);
  const [caption,setCaption]=useState('');
  const [mode,setMode]=useState<'idle'|'captions'|'voice'|'tone'>('idle');
  const [status,setStatus]=useState('准备就绪');
  const [voice,setVoice]=useState<SpeechSynthesisVoice|null>(null);
  const generation=useRef(0);
  const timer=useRef<ReturnType<typeof setTimeout>|undefined>(undefined);
  const speaking=useRef<SpeechSynthesisUtterance|null>(null);
  const lastKnownVoice=useRef<SpeechSynthesis|null>(null);
  const audio=useRef<AudioContext|null>(null);
  const reset=()=>{
    generation.current++;
    clearTimeout(timer.current);
    if(audio.current){void audio.current.close().catch(()=>{});audio.current=null;}
    if(speaking.current){speaking.current=null;lastKnownVoice.current?.cancel();}
  };
  useEffect(()=>{
    const synth=window.speechSynthesis;
    if(!synth)return reset;
    lastKnownVoice.current=synth;
    const update=()=>setVoice(synth.getVoices().find(item=>item.localService&&/^zh(?:-|$)/i.test(item.lang))??null);
    update();synth.addEventListener('voiceschanged',update);
    return()=>{reset();synth.removeEventListener('voiceschanged',update);};
  },[]);
  const play=(kind:'captions'|'voice'|'tone')=>{
    if(!script.trim())return;
    reset();const id=generation.current;
    const phrases=script.trim().match(/[^。！？；!?\n]+[。！？；!?]?/gu)?.map(v=>v.trim()).filter(Boolean)||[script.trim()];
    setCaption(phrases[0]);
    const finish=(message:string)=>{if(id!==generation.current)return;speaking.current=null;setMode('idle');setStatus(message);};
    if(kind==='voice'){
      const synth=lastKnownVoice.current;
      const localVoice=voice&&synth?.getVoices().find(item=>item.localService&&item.voiceURI===voice.voiceURI);
      if(!synth||!localVoice||!window.SpeechSynthesisUtterance){finish('本机中文语音不可用，可改用字幕。');return;}
      const utterance=new SpeechSynthesisUtterance(script.trim());
      utterance.voice=localVoice;utterance.lang=localVoice.lang;utterance.rate=.95;
      utterance.onend=()=>finish('本机播报结束。');
      utterance.onerror=()=>finish('本机语音无法播放，请改用字幕。');
      utterance.onboundary=event=>{if(id!==generation.current)return;const available=script.trim().slice(event.charIndex).match(/^[^。！？；!?\n]+[。！？；!?]?/u)?.[0]?.trim();if(available)setCaption(available);};
      speaking.current=utterance;setMode('voice');setStatus('本机语音播报中');
      try{synth.speak(utterance);}catch{finish('本机语音不可用，请改用字幕。');}
      return;
    }
    if(kind==='tone'){
      if(!window.AudioContext){finish('此浏览器无法生成提示音；可改用字幕。');return;}
      try{audio.current=new AudioContext();void audio.current.resume().catch(()=>{if(id===generation.current)setStatus('浏览器未开启提示音；字幕演示仍可用。');});}catch{finish('此浏览器无法生成提示音；可改用字幕。');return;}
    }
    setMode(kind);setStatus(kind==='tone'?'字幕与浏览器提示音 · 不是语音朗读':'字幕演示中 · 无声音');
    const next=(i:number)=>{
      if(id!==generation.current)return;
      if(i>=phrases.length){if(audio.current){void audio.current.close().catch(()=>{});audio.current=null;}finish('字幕演示结束。');return;}
      if(audio.current){const ctx=audio.current;const start=ctx.currentTime;const note=ctx.createOscillator();const envelope=ctx.createGain();note.type='sine';note.frequency.setValueAtTime(452,start);note.frequency.exponentialRampToValueAtTime(635,start+.1);envelope.gain.setValueAtTime(.0001,start);envelope.gain.exponentialRampToValueAtTime(.08,start+.03);envelope.gain.exponentialRampToValueAtTime(.0001,start+.21);note.connect(envelope).connect(ctx.destination);note.start(start);note.stop(start+.22);}
      setCaption(phrases[i]);timer.current=setTimeout(()=>next(i+1),Math.min(6500,Math.max(1200,phrases[i].length*150)));
    };
    next(0);
  };
  const active=mode!=='idle';
  return <div className="local-rehearsal">
    <div className={`rehearsal-stage ${active?'rehearsal-active':''}`} aria-label="本地示意形象与字幕">
      <div className="rehearsal-stage-label"><span className="dot"/> 原创示意形象 · 免费模拟</div>
      <RehearsalAvatar/>
      <div className="rehearsal-caption"><div className="rehearsal-wave" aria-hidden>{bars.map((height,i)=><i key={i} style={{height,animationDelay:`${i*31}ms`}}/>)}</div><p>{caption||'播放字幕或本机语音，查看试播效果。'}</p></div>
    </div>
    <div className="rehearsal-controls"><label htmlFor="rehearsal-script">本地试播台词</label><textarea id="rehearsal-script" value={script} rows={3} maxLength={420} disabled={active} onChange={e=>setScript(e.target.value)}/><div className="rehearsal-actions"><button className="button primary" disabled={active||!script.trim()} onClick={()=>play('captions')}><Captions size={17}/> 播放字幕演示</button><button className="button outline" disabled={!voice||active||!script.trim()} onClick={()=>play('voice')}><Volume2 size={17}/> 本机中文语音</button><button className="button outline" disabled={active||!script.trim()} onClick={()=>play('tone')}><Music2 size={16}/> 字幕与本地提示音</button><button className="button outline" disabled={!active} onClick={()=>{reset();setMode('idle');setStatus('已打断本次浏览器试播。');}}><Square size={14}/> 打断试播</button></div><p className="muted" role="status"><AudioLines size={15}/> {status}{!voice?' · 未检测到本机中文语音，字幕仍可用':''}</p><p className="rehearsal-safety"><ShieldCheck size={16}/> 不上传台词，不启用摄像头或麦克风，不分配 GPU、不计费，也不会对外直播。</p></div>
  </div>;
}
