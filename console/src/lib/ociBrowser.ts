import type { ReferenceNode, ReferenceTopology } from '../client/types.gen';
import { client } from '../client/client.gen';
import { unwrap } from './api';

const segment = /^[a-z0-9][a-z0-9._-]*$/;
const tag = /^[\w][\w.-]{0,127}$/;
const digest = /^sha256:[a-f0-9]{64}$/;
const mediaTypes = [
  'application/vnd.oci.image.index.v1+json',
  'application/vnd.oci.image.manifest.v1+json',
  'application/vnd.docker.distribution.manifest.list.v2+json',
  'application/vnd.docker.distribution.manifest.v2+json',
];

const validImage = (image: string) => image.split('/').every((s) => segment.test(s));
const validDigest = (value: unknown): value is string => typeof value === 'string' && digest.test(value);

export function parseOciTagPath(path: string) {
  const prefix = 'manifests/tags/';
  if (!path.startsWith(prefix)) return null;
  const rest = path.slice(prefix.length);
  const slash = rest.lastIndexOf('/');
  if (slash <= 0) return null;
  const image = rest.slice(0, slash);
  const ref = rest.slice(slash + 1);
  return validImage(image) && tag.test(ref) ? { image, tag: ref } : null;
}

export function ociPath(repo: string, image?: string, ref?: string): string {
  if (!segment.test(repo) || (image && !validImage(image)) ||
      (ref && (!image || (!tag.test(ref) && !validDigest(ref))))) {
    throw new Error('Invalid OCI path');
  }
  const root = '/v2/' + encodeURIComponent(repo);
  const name = image?.split('/').map(encodeURIComponent).join('/');
  if (!name) return root + '/_catalog';
  if (!ref) return root + '/' + name + '/tags/list';
  return root + '/' + name + '/manifests/' + ref;
}

async function get(path: string, signal: AbortSignal, manifest = false) {
  // The OCI Distribution routes are protocol endpoints, not management API operations.
  // Apply the configured Console auth client to validated relative paths only.
  const result = await client.get({
    url: path, signal, redirect: 'error',
    headers: { Accept: manifest ? mediaTypes.join(', ') : 'application/json' },
  });
  return { payload: unwrap(result) as unknown, headers: result.response?.headers };
}

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
}

export async function fetchOciList(repo: string, image: string | undefined, last: string, query: string, signal: AbortSignal) {
  const params = new URLSearchParams({ n: '50', view: 'images' });
  if (last) params.set('last', last);
  if (query) params.set('q', query);
  if (image) params.set('order', 'version-desc');
  const res = await get(ociPath(repo, image) + '?' + params, signal);
  const list = record(res.payload)[image ? 'tags' : 'repositories'];
  const items = Array.isArray(list)
    ? list.filter((v): v is string => typeof v === 'string' && (image ? tag.test(v) : validImage(v))) : [];
  const tail = items.at(-1);
  // Do not follow a server-supplied URL with the browser's session credential.
  return { items, next: tail && tail !== last && /rel="next"/i.test(res.headers?.get('Link') ?? '') ? tail : undefined };
}

export function readOciManifest(value: unknown) {
  const raw = record(value);
  const manifests = Array.isArray(raw.manifests) ? raw.manifests : [];
  const platforms = manifests.flatMap((item: unknown) => {
    const d = record(item);
    const p = record(d.platform);
    if (!validDigest(d.digest) || typeof p.os !== 'string' || typeof p.architecture !== 'string' ||
        !p.os || !p.architecture || p.os === 'unknown' || p.architecture === 'unknown' ||
        record(d.annotations)['vnd.docker.reference.type'] === 'attestation-manifest') return [];
    return [{ digest: d.digest, label: [p.os, p.architecture, typeof p.variant === 'string' ? p.variant : ''].filter(Boolean).join('/') }];
  });
  const layers = (Array.isArray(raw.layers) ? raw.layers : []).flatMap((item: unknown) => {
    const d = record(item);
    return validDigest(d.digest) && typeof d.size === 'number' && Number.isSafeInteger(d.size) && d.size >= 0
      ? [{ digest: d.digest, size: d.size }] : [];
  });
  const config = record(raw.config);
  const configDigest = validDigest(config.digest) ? config.digest : undefined;
  return { platforms, layers, configDigest, isIndex: Array.isArray(raw.manifests), otherDescriptors: manifests.length - platforms.length };
}

export async function fetchOciManifest(repo: string, image: string, ref: string, signal: AbortSignal) {
  const res = await get(ociPath(repo, image, ref), signal, true);
  const hash = res.headers?.get('Docker-Content-Digest');
  return { ...readOciManifest(res.payload), digest: validDigest(hash) ? hash : undefined };
}

export async function readOciTagDigest(repo: string, image: string, ref: string, signal: AbortSignal) {
  if (!tag.test(ref)) throw new Error('Expected a named tag');
  const result = await client.head({
    url: ociPath(repo, image, ref), signal, redirect: 'error', cache: 'no-store', parseAs: 'text',
    headers: { Accept: mediaTypes.join(', ') },
  });
  const hash = result.response?.headers.get('Docker-Content-Digest');
  if (!result.response?.ok || !validDigest(hash)) throw new Error('Tag digest unavailable');
  return hash;
}

// Scoped readers see only descriptors from manifests they have already read.
export function directTopology(manifest: Awaited<ReturnType<typeof fetchOciManifest>>, label: string): ReferenceTopology | undefined {
  if (!manifest.digest) return undefined;
  const items: ReferenceNode[] = [{ kind: manifest.isIndex ? 'index' : 'manifest', digest: manifest.digest, label }];
  const included = new Set<string>();
  let truncated = manifest.otherDescriptors > 0;
  const include = (item: ReferenceNode) => {
    if (included.has(item.digest)) return;
    if (items.length >= 384) { truncated = true; return; }
    included.add(item.digest);
    items.push(item);
  };
  for (const p of manifest.platforms) include({ kind: 'manifest', ...p });
  if (manifest.configDigest) include({ kind: 'config', digest: manifest.configDigest });
  for (const layer of manifest.layers) include({ kind: 'layer', digest: layer.digest, sizeBytes: layer.size });
  return { items, total: items.length, links: items.slice(1).map((_, i) => ({ source: 0, target: i + 1 })), truncated };
}
