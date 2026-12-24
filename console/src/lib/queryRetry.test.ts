import { describe, expect, it } from 'vitest';
import { ApiError } from './api';
import { shouldRetryQuery } from './queryRetry';

describe('shouldRetryQuery', () => {
  it.each([400, 401, 403, 404, 409, 422, 429])('does not retry HTTP %i client errors', (status) => {
    const err = new ApiError(status, 'client_error', 'Client error');
    expect(shouldRetryQuery(0, err)).toBe(false);
    expect(shouldRetryQuery(1, err)).toBe(false);
  });

  it.each([500, 502, 503, 504])('retries HTTP %i server errors up to two times', (status) => {
    const err = new ApiError(status, 'server_error', 'Server error');
    expect(shouldRetryQuery(0, err)).toBe(true);
    expect(shouldRetryQuery(1, err)).toBe(true);
    expect(shouldRetryQuery(2, err)).toBe(false);
  });

  it('retries transient network errors up to two times', () => {
    const err = new TypeError('Failed to fetch');
    expect(shouldRetryQuery(0, err)).toBe(true);
    expect(shouldRetryQuery(1, err)).toBe(true);
    expect(shouldRetryQuery(2, err)).toBe(false);
  });
});
