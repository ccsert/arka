import type { SearchAssetItem } from '../client/types.gen';
import { fileOnly } from './repositoryQueries';
import { parseOciTagPath } from './ociBrowser';

type ArtifactIdentity = Pick<SearchAssetItem, 'format' | 'namespace' | 'name' | 'version' | 'path'>;

export function artifactLabel(item: ArtifactIdentity) {
  const filename = item.path.slice(item.path.lastIndexOf('/') + 1);
  const tag = item.format === 'oci' ? parseOciTagPath(item.path) : null;
  if (tag) return { name: tag.image, version: tag.tag, filename, manifest: true };
  if (!item.name || fileOnly(item.format)) {
    return { name: filename || item.name, version: '', filename, manifest: false };
  }
  const prefix = item.namespace ? item.namespace + '/' : '';
  const name = item.name.startsWith(prefix) ? item.name : prefix + item.name;
  return { name, version: item.version, filename, manifest: false };
}
