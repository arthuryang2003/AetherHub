import type { Metadata } from 'next';
import {connection} from 'next/server';
import './globals.css';

export const metadata: Metadata = {
  title: 'AetherHub · Agent 应用商店',
  description: '发掘、试用与管理开源 Agent 的商户工作台。',
};

export default async function RootLayout({children}: Readonly<{children: React.ReactNode}>) {
  if(process.env.NEXT_PUBLIC_PUBLIC_BEARER==='1')await connection();
  return <html lang="zh-CN"><body>{children}</body></html>;
}
