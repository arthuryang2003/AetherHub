import {useEffect,useState} from 'react';

const configuredStudioUrl = new URL(process.env.NEXT_PUBLIC_STUDIO_URL||'http://127.0.0.1:3001');
const studioDisabled = process.env.NEXT_PUBLIC_DISABLE_STUDIO==='1'||process.env.NEXT_PUBLIC_PUBLIC_BEARER==='1'||process.env.NEXT_PUBLIC_AUTH_MODE==='email-cookie';
export const studioOrigin = configuredStudioUrl.origin;

const isLoopback = (hostname:string) => {
  const host=hostname.toLowerCase().replace(/\.$/,'');
  return host==='localhost'||host==='[::1]'||/^127(?:\.\d{1,3}){3}$/.test(host);
};

export function studioPolicy(platform:Pick<Location,'hostname'|'protocol'>, studio=configuredStudioUrl, disabled=studioDisabled):boolean{
  const localPlatform=isLoopback(platform.hostname);
  const localStudio=isLoopback(studio.hostname);
  const normalize=(value:string)=>value.toLowerCase().replace(/\.$/,'');
  if(disabled||normalize(platform.hostname)===normalize(studio.hostname))return false;
  if(localPlatform&&localStudio)return studio.protocol==='https:'||(platform.protocol==='http:'&&studio.protocol==='http:');
  return !localStudio && platform.protocol==='https:' && studio.protocol==='https:';
}

export function useStudioAllowed(){
  const [allowed,setAllowed]=useState<boolean|null>(null);
  useEffect(()=>setAllowed(studioPolicy(window.location)),[]);
  return allowed;
}
