// The build pins one session transport; Core must report the same auth_mode or sign-in stays closed.
// Transport and product policy are separate: both public modes share policy, not credentials.
export type AuthMode='cookie'|'public-bearer'|'email-cookie';

export function resolveAuthMode(env: Record<string, string | undefined> = process.env): AuthMode {
  if (env.NEXT_PUBLIC_PUBLIC_BEARER === '1' || env.NEXT_PUBLIC_AUTH_MODE === 'public-bearer') return 'public-bearer';
  if (env.NEXT_PUBLIC_AUTH_MODE === 'cookie') return 'cookie';
  return 'email-cookie';
}

export const authMode:AuthMode=resolveAuthMode();
export const publicBearerMode=authMode==='public-bearer';
export const emailCookieMode=authMode==='email-cookie';
export const publicWorkspace=publicBearerMode||emailCookieMode;
