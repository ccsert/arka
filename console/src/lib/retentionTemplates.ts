import type { Repository, UpsertRetentionPolicyRequest } from '../client/types.gen';

export type RetentionTemplateID = 'ociCi' | 'ociPrerelease' | 'mavenSnapshots' | 'rawArchive';

export interface RetentionTemplate {
  id: RetentionTemplateID;
  rule: UpsertRetentionPolicyRequest;
}

const protectedTags = '^manifests/tags/.*/(latest|stable|prod|production|release)([-_].*)?$';
const ociTagPrefix = 'manifests/tags/';

export function retentionTemplates(repo: Pick<Repository, 'format' | 'type'>): RetentionTemplate[] {
  if (repo.type !== 'hosted') return [];
  const template = (id: RetentionTemplateID, age: number, keep: number, prefix: string, include = '', exclude = ''): RetentionTemplate => ({
    id, rule: { enabled: false, maxAgeDays: age, keepLastVersions: keep, pathPrefix: prefix,
      includeRegex: include, excludeRegex: exclude, minSizeBytes: 0 },
  });
  if (repo.format === 'oci') {
    return [
      template('ociCi', 30, 10, ociTagPrefix, '^manifests/tags/.*/(ci|dev|pr|preview)[-_.][^/]+$', protectedTags),
      template('ociPrerelease', 60, 10, ociTagPrefix, '^manifests/tags/.*/v?[0-9]+(\\.[0-9]+){1,3}-(alpha|beta|rc|dev)([.-][^/]+)?$', protectedTags),
    ];
  }
  if (repo.format === 'maven') {
    return [template('mavenSnapshots', 30, 5, '', '/[^/]+-SNAPSHOT/')];
  }
  if (repo.format === 'raw') {
    return [template('rawArchive', 90, 20, '')];
  }
  return [];
}
