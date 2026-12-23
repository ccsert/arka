import { expect, it } from 'vitest';
import { artifactLabel } from './artifactLabel';

const pkg = { format: 'npm', namespace: '@team', name: 'cli', version: '1.0.0-rc.2', path: '@team/cli/-/cli-1.0.0-rc.2.tgz' };

it('shows a scoped name once and keeps the version separate', () => {
  for (const name of ['cli', '@team/cli']) {
    expect(artifactLabel({ ...pkg, name })).toMatchObject({ name: '@team/cli', version: pkg.version });
  }
});

it('distinguishes tags, package coordinates and files without metadata', () => {
  expect(artifactLabel({ ...pkg, format: 'oci', path: 'manifests/tags/org/app/latest' }))
    .toMatchObject({ name: 'org/app', version: 'latest', manifest: true });
  expect(artifactLabel({ ...pkg, format: 'raw', path: 'report/run/index.html' }))
    .toMatchObject({ name: 'index.html', version: '' });
  expect(artifactLabel({ ...pkg, name: '', path: 'data/README' })).toMatchObject({ name: 'README', version: '' });
});
