type IceEnvelope={ice_servers?:unknown;ice_transport_policy?:unknown};
const clean=(item:unknown,max:number):item is string=>typeof item==='string'&&item.length>0&&item.length<=max&&!/[\u0000-\u0020\u007f]/.test(item);
const endpoint=/^(stun|stuns|turn|turns):(?:[A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(?::[0-9]{1,5})?(?:\?transport=(?:udp|tcp))?$/;

// The control plane is the only ICE authority. Never accept a URL supplied by a
// browser form or use a public STUN default. Public preview requires TURN/TLS.
export function validateTrialIce(value:IceEnvelope|null,requireRelay:boolean):RTCConfiguration|null{
  if(!value)return null;
  const policy=value.ice_transport_policy;
  const input=value.ice_servers;
  if((policy!=='all'&&policy!=='relay')||!Array.isArray(input)||input.length>6)return null;
  if(requireRelay&&(policy!=='relay'||input.length===0))return null;
  const iceServers:RTCIceServer[]=[];
  for(const entry of input){
    if(!entry||typeof entry!=='object')return null;
    const {urls,username,credential}=entry as Record<string,unknown>;
    const addresses=typeof urls==='string'?[urls]:urls;
    if(!Array.isArray(addresses)||!addresses.length||addresses.length>4||!addresses.every(url=>clean(url,300)&&endpoint.test(url)))return null;
    if(requireRelay&&!addresses.every(url=>url.startsWith('turns:')&&!url.endsWith('transport=udp')))return null;
    const usesTurn=addresses.some(url=>url.startsWith('turn:')||url.startsWith('turns:'));
    if(usesTurn&&(!clean(username,512)||!clean(credential,1024)))return null;
    iceServers.push({urls:addresses as string[],...(usesTurn?{username:username as string,credential:credential as string}:{})});
  }
  if(policy==='relay'&&!iceServers.some(server=>(server.urls as string[]).some(url=>url.startsWith('turn:')||url.startsWith('turns:'))))return null;
  return {iceServers,iceTransportPolicy:policy,bundlePolicy:'max-bundle'};
}
