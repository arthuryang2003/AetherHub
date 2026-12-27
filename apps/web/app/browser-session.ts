// Legacy public-bearer mode only. The email-cookie mode never holds a credential in page memory.

export function memorySession(){
  let session:{token:string;expires?:number}|null=null;
  let expiryTimer:ReturnType<typeof setTimeout>|undefined;
  const clear=()=>{session=null;if(expiryTimer!==undefined){clearTimeout(expiryTimer);expiryTimer=undefined;}};
  const listeners=new Set<()=>void>();
  const invalidate=(expected?:string)=>{
    if(!session||(expected!==undefined&&session.token!==expected))return;
    clear();
    for(const listener of listeners)listener();
  };
  return {
    accept(token:unknown, expiresAt:unknown){
      if(typeof token!=='string'||!/^[-_A-Za-z0-9]{32,512}$/.test(token))return false;
      const expires=typeof expiresAt==='string'?Date.parse(expiresAt):undefined;
      if(expires!==undefined&&(!Number.isFinite(expires)||expires<=Date.now()))return false;
      clear();session={token,expires};
      if(expires!==undefined)expiryTimer=setTimeout(()=>invalidate(token),Math.min(2_147_483_647,expires-Date.now()));
      return true;
    },
    take(){if(session?.expires!==undefined&&session.expires<=Date.now())invalidate();return session?.token;},
    clear,
    invalidate,
    watch(listener:()=>void){listeners.add(listener);return ()=>{listeners.delete(listener);};},
  };
}

export const bearerSession=memorySession();
