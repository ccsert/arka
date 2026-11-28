import { version as releaseBaseline } from '../../package.json';

export function formatRegistryVersion(runtimeVersion?: string): string {
  const runtime = runtimeVersion?.trim().replace(/^v/i, '');
  const version = runtime && runtime.toLowerCase() !== 'dev' ? runtime : releaseBaseline;
  return `v${version}`;
}
