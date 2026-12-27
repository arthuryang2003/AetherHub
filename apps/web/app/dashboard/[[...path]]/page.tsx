import {isAssistant} from '../../v2-chat-policy';
import {notFound} from 'next/navigation';
import {emailCookieMode} from '../../auth-mode';
import {DashboardPage} from '../../v2-dashboard';

export default async function Page({params}: {params: Promise<{path?: string[]}>}) {
  if (!emailCookieMode) notFound();
  const {path = []} = await params;
  const [section, id] = path;
  if (path.length > 2 || (id && section !== 'apps' && section !== 'chat' && section !== 'runs') ||
      (section === 'apps' && !id) || (section === 'chat' && id && !isAssistant(id)) ||
      (section && !['my-apps', 'market', 'apps', 'chat', 'runs', 'devices', 'models', 'wallet', 'account'].includes(section))) notFound();
  return <DashboardPage section={section ?? 'new'} id={id}/>;
}
