import {randomBytes} from 'node:crypto';
import {NextResponse,type NextRequest} from 'next/server';

export function proxy(request:NextRequest){
  if(process.env.NEXT_PUBLIC_PUBLIC_BEARER!=='1')return NextResponse.next();
  const nonce=randomBytes(24).toString('base64');
  const csp=`default-src 'none'; script-src 'self' 'nonce-${nonce}' 'strict-dynamic'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; media-src 'self' blob:; connect-src 'self'; frame-src 'none'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'`;
  const headers=new Headers(request.headers);
  headers.set('Content-Security-Policy',csp);
  const response=NextResponse.next({request:{headers}});
  response.headers.set('Content-Security-Policy',csp);
  response.headers.set('Cache-Control','no-store');
  return response;
}

export const config={matcher:['/((?!api/|_next/static/|_next/image/|favicon.ico).*)']};
