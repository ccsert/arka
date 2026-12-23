import { describe, expect, it } from 'vitest';
import { directoryLink, directoryReturn, standaloneIndex } from './directoryLinks';

const id = '12345678-1234-1234-1234-123456789abc';
const repo = { id, name: 'private', type: 'hosted', anonymousRead: false } as const;

describe('standalone directories', () => {
  it('keeps protected links in the console and round-trips encoded names', () => {
    const path = '构建 #42/a + 100%/';
    const index = standaloneIndex(repo, path, true);
    expect(index).toBe('/directory/' + id + directoryLink(path));
    const result = directoryReturn(index + '&report=one+%2B+two.html&token=omit&redirect=omit');
    const params = new URLSearchParams(result.split('?')[1]);
    expect([...params.entries()]).toEqual([['tab', 'html'], ['dir', path], ['report', 'one + two.html']]);
  });

  it('never returns to an external origin or an arbitrary route after SSO', () => {
    for (const url of [null, '//example.com', 'https://example.com', '/directory/../admin', '/directory/' + id + '/other', '/access']) {
      expect(directoryReturn(url)).toBe('/');
    }
  });

  it('retains public HTML but uses the current reader for authenticated groups', () => {
    const group = { ...repo, name: 'docs', type: 'group', anonymousRead: true } as const;
    expect(standaloneIndex(group, 'a b/', false)).toBe('/browse/docs/a%20b/');
    expect(standaloneIndex(group, '', true)).toBe('/directory/' + id + '?tab=html');
    expect(standaloneIndex({ ...repo, anonymousRead: true }, '', true)).toBe('/browse/private/');
  });
});
