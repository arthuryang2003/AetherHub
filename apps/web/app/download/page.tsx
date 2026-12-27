import {notFound} from 'next/navigation';
import {emailCookieMode} from '../auth-mode';
import {DownloadPage} from '../v2-home';

export default function Page() {
  if (!emailCookieMode) notFound();
  return <DownloadPage/>;
}
