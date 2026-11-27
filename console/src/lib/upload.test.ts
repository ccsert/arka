import { describe, expect, it } from 'vitest';
import { encodeRepoPath, normalizeTargetPath, parseUploadError } from './upload';

describe('upload helpers', () => {
  it('normalizes target path with optional prefix cleanly', () => {
    expect(normalizeTargetPath('', 'app.tar.gz')).toBe('app.tar.gz');
    expect(normalizeTargetPath('/releases/v1.0/', '/app.tar.gz')).toBe('releases/v1.0/app.tar.gz');
    expect(normalizeTargetPath('libs/core', 'pkg-1.2.jar')).toBe('libs/core/pkg-1.2.jar');
  });

  it('encodes path segments without encoding slashes', () => {
    expect(encodeRepoPath('releases/v1.0/my file+1.tgz')).toBe('releases/v1.0/my%20file%2B1.tgz');
  });

  it('parses RFC 9457 Problem Details JSON into friendly message + requestId', () => {
    const raw = JSON.stringify({
      type: 'https://arka.dev/errors/quota_exceeded',
      title: 'Quota Exceeded',
      status: 413,
      detail: 'Repository storage quota exceeded (100 MB limit)',
      requestId: 'req-abc-42',
    });
    expect(parseUploadError(413, raw)).toEqual({
      message: 'Repository storage quota exceeded (100 MB limit)',
      requestId: 'req-abc-42',
    });
  });

  it('never leaks raw JSON or HTML when parsing malformed error responses', () => {
    expect(parseUploadError(500, '{"unclosed', 'req-hdr-1')).toEqual({
      message: 'Upload failed (HTTP 500)',
      requestId: 'req-hdr-1',
    });
    expect(parseUploadError(502, '<html><body>Bad Gateway</body></html>')).toEqual({
      message: 'Upload failed (HTTP 502)',
      requestId: undefined,
    });
    expect(parseUploadError(403, 'Repository is read-only')).toEqual({
      message: 'Repository is read-only',
      requestId: undefined,
    });
  });
});
