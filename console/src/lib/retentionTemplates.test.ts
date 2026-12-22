import { expect, it } from 'vitest';
import { retentionTemplates } from './retentionTemplates';

it('only supplies supported hosted templates and creates every policy disabled', () => {
  for (const format of ['oci', 'maven', 'raw']) {
    const templates = retentionTemplates({ format, type: 'hosted' });
    expect(templates.length).toBeGreaterThan(0);
    expect(templates.every(({ rule }) => rule.enabled === false)).toBe(true);
  }
  expect(retentionTemplates({ format: 'oci', type: 'group' })).toEqual([]);
  expect(retentionTemplates({ format: 'oci', type: 'proxy' })).toEqual([]);
  expect(retentionTemplates({ format: 'npm', type: 'hosted' })).toEqual([]);
});

it('does not select Docker production or GA tags and excludes Maven releases', () => {
  const eligible = (format: string, templateId: string, path: string) => {
    const rule = retentionTemplates({ format, type: 'hosted' }).find(({ id }) => id === templateId)?.rule;
    if (!rule) throw new Error('Missing template');
    return path.startsWith(rule.pathPrefix ?? '') &&
      (!rule.includeRegex || new RegExp(rule.includeRegex).test(path)) &&
      (!rule.excludeRegex || !new RegExp(rule.excludeRegex).test(path));
  };
  expect(eligible('oci', 'ociCi', 'manifests/tags/team/app/dev-234')).toBe(true);
  expect(eligible('oci', 'ociPrerelease', 'manifests/tags/team/app/2.31.0-dev.949.abcdef')).toBe(true);
  for (const tag of ['latest', 'stable', 'prod', '2.31.0', 'stable-prod', 'release-2026']) {
    for (const mode of ['ociCi', 'ociPrerelease']) {
      expect(eligible('oci', mode, 'manifests/tags/team/app/' + tag)).toBe(false);
    }
  }
  expect(eligible('oci', 'ociCi', 'blobs/ci-234')).toBe(false);
  expect(eligible('maven', 'mavenSnapshots', 'org/example/app/2.1-SNAPSHOT/app-2.1-20261128.040000-5.jar')).toBe(true);
  expect(eligible('maven', 'mavenSnapshots', 'org/example/app/2.1/app-2.1.jar')).toBe(false);
});
