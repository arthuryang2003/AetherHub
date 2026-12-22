import {apiResponse,esc,publicBearerMode} from './api-client';

type SnapshotHandlers={snapshot:(data:string)=>void;online:(value:boolean)=>void;refresh:()=>void};

// A bounded parser for the Core event-stream protocol. The stream is UTF-8 and
// may split CRLF, codepoints, or a snapshot over arbitrary read boundaries.
export function snapshotParser(emit:(data:string)=>void){
  let buffered='',eventName='',data:string[]=[],dataLength=0;
  const reset=()=>{eventName='';data=[];dataLength=0;};
  return (text:string)=>{
    buffered+=text;
    if(buffered.length>1024*1024)throw new Error('Snapshot stream exceeds limit');
    let newline:number;
    while((newline=buffered.indexOf('\n'))>=0){
      const line=buffered.slice(0,newline).replace(/\r$/,'');buffered=buffered.slice(newline+1);
      if(!line){if(eventName==='snapshot'&&data.length)emit(data.join('\n'));reset();continue;}
      if(line[0]===':')continue;
      const colon=line.indexOf(':');
      const field=colon<0?line:line.slice(0,colon);
      const value=colon<0?'':line.slice(colon+1).replace(/^ /,'');
      if(field==='event')eventName=value;
      if(field==='data'){dataLength+=value.length+1;if(dataLength>1024*1024)throw new Error('Snapshot payload exceeds limit');data.push(value);}
    }
  };
}

export function watchSnapshots(runId:string, handlers:SnapshotHandlers){
  const path=`/runs/${esc(runId)}/events`;
  if(!publicBearerMode){
    const source=new EventSource(`/api${path}`);
    source.addEventListener('snapshot',(event:MessageEvent<string>)=>handlers.snapshot(event.data));
    source.onopen=()=>{handlers.online(true);handlers.refresh();};
    source.onerror=()=>{handlers.online(false);handlers.refresh();};
    return ()=>source.close();
  }
  const controller=new AbortController();
  let retry:ReturnType<typeof setTimeout>|undefined;
  let consecutiveFailures=0;
  const connect=async()=>{
    try{
      const response=await apiResponse(path,{signal:controller.signal,headers:{Accept:'text/event-stream'}});
      if(controller.signal.aborted)return;
      if([401,403,404].includes(response.status)){handlers.online(false);await response.body?.cancel();return;}
      if(!response.ok||!response.body||!response.headers.get('content-type')?.startsWith('text/event-stream')){await response.body?.cancel();throw new Error('No snapshot stream');}
      const reader=response.body.getReader();
      const decoder=new TextDecoder();
      const handle=snapshotParser(handlers.snapshot);
      handlers.online(true);handlers.refresh();
      try{
        while(!controller.signal.aborted){
          const {done,value}=await reader.read();
          if(done)break;
          consecutiveFailures=0;
          handle(decoder.decode(value,{stream:true}));
        }
      } finally {
        await reader.cancel().catch(()=>{});
      }
    } catch { /* Keep the last server snapshot, then reconnect without creating a run. */ }
    if(controller.signal.aborted)return;
    handlers.online(false);handlers.refresh();
    retry=setTimeout(connect,Math.min(1000*2**consecutiveFailures++,10000));
  };
  void connect();
  return ()=>{controller.abort();if(retry!==undefined)clearTimeout(retry);};
}
