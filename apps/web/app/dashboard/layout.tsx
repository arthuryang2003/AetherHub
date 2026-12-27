import {notFound} from 'next/navigation';
import {emailCookieMode} from '../auth-mode';
import {ConsoleLayout} from '../v2-console';

export default function Layout({children}: {children: React.ReactNode}) {
  if (!emailCookieMode) notFound();
  return <ConsoleLayout>{children}</ConsoleLayout>;
}
