// Who may call a path from this web client.
// public: answered without an account. sign-in: may set a cookie, needs no account.
// browser: same-origin session. blocked: device-credential routes a page must never call.
export type ApiRoute='public'|'sign-in'|'browser'|'blocked';
const browserDownloads:Record<string,string>={'/node/downloads/windows':'GET','/node/downloads/windows/terms':'GET','/node/downloads/windows/consent':'POST'};
export function apiRoute(path:string,method='GET'):ApiRoute{
  const verb=method.toUpperCase();
  let plain:string;
  try{plain=decodeURIComponent(path.split(/[?#]/,1)[0]);}catch{return 'blocked';}
  if(/(^|\/)\.{1,2}(\/|$)|\\|\/\/|[\u0000-\u001f]/.test(plain))return 'blocked';
  if(/^\/node(\/|$)/i.test(plain)){
    if(plain==='/node/downloads'&&verb==='GET')return 'public';
    return Object.hasOwn(browserDownloads,plain)&&browserDownloads[plain]===verb?'browser':'blocked';
  }
  if(verb==='GET'&&(/^\/apps(?:\/[-a-z0-9]+(?:\/versions)?)?$/.test(plain)||plain==='/capabilities'))return 'public';
  if(verb==='POST'&&['/session','/register','/auth/email/start','/auth/email/verify'].includes(plain))return 'sign-in';
  return 'browser';
}
