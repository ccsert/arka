import { describe, expect, it } from 'vitest';
import { ApiError, formatBytes, formatDate, unwrap, unwrapVoid } from './api';
import { copyToClipboard, extractErrorInfo } from './clipboard';

describe('extractErrorInfo', () => {
  it('extracts message and requestId from ApiError', () => {
    const err = new ApiError(403, 'forbidden', 'Admin role required', 'req-123');
    expect(extractErrorInfo(err)).toEqual({
      message: 'Admin role required',
      requestId: 'req-123',
    });
  });

  it('extracts message from standard Error and strings', () => {
    expect(extractErrorInfo(new Error('network down'))).toEqual({
      message: 'network down',
    });
    expect(extractErrorInfo('plain failure')).toEqual({
      message: 'plain failure',
    });
    expect(extractErrorInfo(null, 'fallback msg')).toEqual({
      message: 'fallback msg',
    });
  });
});

describe('copyToClipboard', () => {
  it('returns false for empty text', async () => {
    expect(await copyToClipboard('')).toBe(false);
  });
});

describe('api helpers', () => {
  it('labels base-1024 storage and transfer sizes with IEC units', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1023)).toBe('1023 B');
    expect(formatBytes(1024)).toBe('1.0 KiB');
    expect(formatBytes(1536)).toBe('1.5 KiB');
    expect(formatBytes(10 * 1024 * 1024)).toBe('10 MiB');
    expect(formatBytes(447 * 2 ** 30)).toBe('447 GiB');
    expect(formatBytes(2 ** 40)).toBe('1.0 TiB');
  });

  it('handles empty or invalid dates gracefully', () => {
    expect(formatDate(null)).toBe('—');
    expect(formatDate(undefined)).toBe('—');
    expect(formatDate('not-a-date')).toBe('not-a-date');
  });

  it('decodes RFC 9457 Problem Details with requestId in unwrap', () => {
    const response = new Response(null, {
      status: 400,
      headers: { 'X-Request-Id': 'hdr-req-9' },
    });
    expect(() =>
      unwrap({
        error: { status: 400, code: 'invalid_argument', detail: 'bad repo name' },
        response,
      }),
    ).toThrow(ApiError);

    try {
      unwrap({
        error: { status: 400, code: 'invalid_argument', detail: 'bad repo name' },
        response,
      });
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      if (err instanceof ApiError) {
        expect(err.requestId).toBe('hdr-req-9');
        expect(err.code).toBe('invalid_argument');
      }
    }
  });

  it('accepts ok void response in unwrapVoid', () => {
    const okRes = new Response(null, { status: 204 });
    expect(() => unwrapVoid({ response: okRes })).not.toThrow();
  });
});
