import type { Repository } from '../client/types.gen';

export function directoryLink(prefix: string) {
  const params = new URLSearchParams({ tab: 'html' });
  if (prefix) params.set('dir', prefix);
  return '?' + params.toString();
}

// A browser navigation cannot attach the Console's Authorization header.
// Keep public, script-free indexes available, including anonymous group views.
export function standaloneIndex(repo: Pick<Repository, 'id' | 'name' | 'anonymousRead' | 'type'>, prefix: string, signedIn: boolean) {
  if (repo.anonymousRead && !(signedIn && repo.type === 'group')) {
    return '/browse/' + [repo.name, ...prefix.split('/').filter(Boolean)].map(encodeURIComponent).join('/') + '/';
  }
  return '/directory/' + encodeURIComponent(repo.id) + directoryLink(prefix);
}

export const directoryReturnKey = 'arka_oidc_directory';

export function directoryReturn(value: string | null) {
  if (!value || !/^\/directory\/[a-f0-9-]{36}(?:\?|$)/i.test(value)) return '/';
  const url = new URL(value, 'https://console.invalid');
  const params = new URLSearchParams({ tab: 'html' });
  for (const key of ['dir', 'report']) {
    const part = url.searchParams.get(key);
    if (part) params.set(key, part);
  }
  return url.pathname + '?' + params.toString();
}
