export const windowsDownloadPath = '/node/downloads/windows';
export const windowsDownloadLimit = 16 * 1024 * 1024;
export const windowsUnsignedProfile = 'cuda-unsigned-test';
const testerPolicy = 'active-registered-opt-in-v1';
const digestPattern = /^[a-f0-9]{64}$/;

export type WindowsRelease = {
  platform: 'windows'; arch: 'amd64'; version: string; url: string; sha256: string; size_bytes: number;
  terms_version: string; terms_sha256: string; manifest_sha256: string;
  profile: 'base' | 'cuda' | typeof windowsUnsignedProfile; unsigned?: true;
  distribution_policy?: typeof testerPolicy; channel?: 'internal-test';
};

export function verifiedWindowsRelease(value: unknown): WindowsRelease | null {
  if (!value || typeof value !== 'object') return null;
  const release = value as WindowsRelease;
  if (release.platform !== 'windows' || release.arch !== 'amd64' || release.url !== `/api${windowsDownloadPath}`) return null;
  if (typeof release.version !== 'string' || !/^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$/.test(release.version)) return null;
  if (!Number.isSafeInteger(release.size_bytes) || release.size_bytes < 1 || release.size_bytes > windowsDownloadLimit) return null;
  if (release.channel !== undefined && release.channel !== 'internal-test') return null;
  if (release.profile === windowsUnsignedProfile) {
    if (release.unsigned !== true || release.distribution_policy !== testerPolicy) return null;
  } else if ((release.profile !== 'base' && release.profile !== 'cuda') || release.unsigned !== undefined || release.distribution_policy !== undefined) return null;
  if (![release.sha256, release.terms_sha256, release.manifest_sha256].every(value => typeof value === 'string' && digestPattern.test(value))) return null;
  if (typeof release.terms_version !== 'string' || !/^[a-z0-9][a-z0-9.-]{0,63}$/.test(release.terms_version)) return null;
  return release;
}

export function windowsReleaseFor(downloads: unknown, internal: boolean, signedIn: boolean) {
  if (internal && !signedIn || !Array.isArray(downloads)) return undefined;
  return downloads.map(verifiedWindowsRelease).find((release): release is WindowsRelease => !!release &&
    (internal ? release.channel === 'internal-test' : release.channel === undefined) &&
    (signedIn || release.profile !== windowsUnsignedProfile));
}

export const windowsReleaseKey = (r: WindowsRelease) => [r.version, r.sha256, r.terms_version, r.terms_sha256, r.manifest_sha256,
  r.profile, r.unsigned, r.distribution_policy, r.size_bytes, r.channel].join(':');

export const sha256 = async (value: BufferSource) => Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', value)),
  byte => byte.toString(16).padStart(2, '0')).join('');

export async function readWindowsPackage(stream: ReadableStream<Uint8Array>, expectedSize: number, onPercent: (percent: number) => void) {
  if (!Number.isSafeInteger(expectedSize) || expectedSize < 1 || expectedSize > windowsDownloadLimit) throw new Error('安装包大小超出允许范围。');
  const reader = stream.getReader();
  const bytes = new Uint8Array(expectedSize);
  let size = 0;
  let finished = false;
  let percent = 0;
  try {
    for (;;) {
      const result = await reader.read();
      if (result.done) { finished = true; break; }
      if (size + result.value.length > bytes.length) throw new Error('安装包大小不符，文件没有保存。');
      bytes.set(result.value, size);
      size += result.value.length;
      const next = Math.floor(size * 100 / expectedSize);
      if (next !== percent) { percent = next; onPercent(percent); }
    }
    if (size !== bytes.length) throw new Error('安装包下载不完整，文件没有保存。');
    return bytes;
  } finally {
    if (!finished) await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
