import { expect, it } from 'vitest';
import { version as packageVersion } from '../../package.json';
import { formatRegistryVersion } from './buildVersion';

it('uses the release baseline while the runtime version is absent or a development build', () => {
  for (const version of [undefined, '', '  ', 'dev', ' vDEV ']) {
    expect(formatRegistryVersion(version)).toBe(`v${packageVersion}`);
  }
});

it('keeps the runtime prerelease and build metadata with a single v prefix', () => {
  expect(formatRegistryVersion('1.2.0-rc.2+build.5')).toBe('v1.2.0-rc.2+build.5');
  expect(formatRegistryVersion(' v1.3.0 ')).toBe('v1.3.0');
});
