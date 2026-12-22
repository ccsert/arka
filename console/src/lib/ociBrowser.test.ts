import { describe, expect, it } from 'vitest';
import { ociPath, readOciManifest } from './ociBrowser';

const digest = (c: string) => 'sha256:' + c.repeat(64);

describe('OCI Console', () => {
  it('builds same-origin paths for nested image names and tags', () => {
    expect(ociPath('docker-hosted')).toBe('/v2/docker-hosted/_catalog');
    expect(ociPath('docker-hosted', 'team/app')).toBe('/v2/docker-hosted/team/app/tags/list');
    expect(ociPath('docker-hosted', 'team/app', 'rc-1')).toBe('/v2/docker-hosted/team/app/manifests/rc-1');
  });

  it.each(['../x', 'x/%2f', 'https://other.example', 'a//b'])('rejects invalid nested image name %s', (x) => {
    expect(() => ociPath('docker-hosted', x, 'tag')).toThrow();
  });

  it('separates platforms from attestations and preserves layer order and bytes', () => {
    expect(readOciManifest({ manifests: [
      { digest: digest('a'), platform: { os: 'linux', architecture: 'amd64' } },
      { digest: digest('b'), platform: { os: 'linux', architecture: 'arm64', variant: 'v8' } },
      { digest: digest('c'), platform: { os: 'unknown', architecture: 'unknown' } },
      { digest: digest('d'), platform: { os: 'linux', architecture: 'amd64' }, annotations: { 'vnd.docker.reference.type': 'attestation-manifest' } },
    ] })).toMatchObject({
      isIndex: true, platforms: [{ label: 'linux/amd64' }, { label: 'linux/arm64/v8' }], otherDescriptors: 2,
    });
    expect(readOciManifest({ layers: [
      { digest: digest('b'), size: 1030 },
      { digest: digest('a'), size: 3 },
      { digest: 'invalid', size: 4 },
    ] }).layers).toEqual([{ digest: digest('b'), size: 1030 }, { digest: digest('a'), size: 3 }]);
  });
});
