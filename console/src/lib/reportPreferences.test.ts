import { expect, it } from 'vitest';
import { maxFavorites, parsePreferences, remainingPreferences, reportBuild } from './reportPreferences';

it('keeps the report and nested directory intact across build changes', () => {
  expect(reportBuild('ci/builds/007/coverage/index.html')?.pathFor('009')).toBe('ci/builds/009/coverage/index.html');
  expect(reportBuild('ci/build-123/a.htm')?.pathFor('42')).toBe('ci/build-42/a.htm');
  expect(reportBuild('ci/42/report.html')?.number).toBe('42');
  expect(reportBuild('ci/v2.1/report-305.html')).toBeUndefined();
});

it('bounds saved paths and recovers from invalid browser data', () => {
  expect(parsePreferences('{')).toEqual({ home: '', favorites: [] });
  expect(parsePreferences('{"home":3,"favorites":[false,"a","a",null]}')).toEqual({ home: '', favorites: ['a'] });
  expect(parsePreferences(JSON.stringify({ favorites: Array.from({ length: 30 }, (_, n) => String(n)) })).favorites).toHaveLength(maxFavorites);
});

it('preserves unimported local paths and leaves the existing server homepage alone', () => {
  const local = { home: 'mine.html', favorites: ['a.html', 'hidden.html'] };
  expect(remainingPreferences(local, { home: 'first.html', favorites: ['a.html'] })).toEqual({
    home: 'mine.html', favorites: ['hidden.html'],
  });
  expect(remainingPreferences(local, local)).toEqual({ home: '', favorites: [] });
});
