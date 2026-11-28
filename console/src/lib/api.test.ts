import { describe, expect, it } from 'vitest';
import { createClient } from '../client/client';
import { deleteRepository, getHealth, listAuditEvents, updateRepository } from '../client/sdk.gen';
import { unwrap, unwrapVoid } from './api';

const baseUrl = 'https://arka.example.invalid';

describe('generated Console API client', () => {
  it('preserves query parameters, JSON data and pagination headers', async () => {
    const client = createClient({
      baseUrl,
      headers: { Authorization: 'Bearer fixture-token' },
      fetch: async (request) => {
        const outgoing = new Request(request);
        expect(outgoing.url).toBe(`${baseUrl}/api/v1/audits?limit=100&cursor=next%2Fpage`);
        expect(outgoing.headers.get('Authorization')).toBe('Bearer fixture-token');
        return Response.json({ items: [], total: 0 }, { headers: { 'X-Next-Cursor': 'more' } });
      },
    });
    const result = await listAuditEvents({ client, query: { limit: 100, cursor: 'next/page' } });

    expect(unwrap(result)).toEqual({ items: [], total: 0 });
    expect(result.response?.headers.get('X-Next-Cursor')).toBe('more');
  });

  it('preserves Problem Details and the HTTP request ID', async () => {
    const client = createClient({
      baseUrl,
      fetch: async () => Response.json({ code: 'unauthorized', detail: 'Sign in again' }, {
        status: 401,
        headers: { 'X-Request-Id': 'request-123' },
      }),
    });
    const result = await getHealth({ client });

    expect(() => unwrap(result)).toThrow(expect.objectContaining({
      status: 401,
      code: 'unauthorized',
      message: 'Sign in again',
      requestId: 'request-123',
    }));
  });

  it('accepts a successful mutation without a response body', async () => {
    const client = createClient({ baseUrl, fetch: async () => new Response(null, { status: 204 }) });
    const result = await deleteRepository({ client, path: { id: 'repo' } });

    expect(() => unwrapVoid(result)).not.toThrow();
  });

  it('serializes a write-only proxy password in a repository update', async () => {
    const client = createClient({
      baseUrl,
      fetch: async (request) => {
        const outgoing = new Request(request);
        expect(outgoing.method).toBe('PATCH');
        expect(await outgoing.json()).toEqual({ upstream: { proxyPassword: 'fixture-password' } });
        return Response.json({ id: 'repo' });
      },
    });
    const result = await updateRepository({
      client,
      path: { id: 'repo' },
      body: { upstream: { proxyPassword: 'fixture-password' } },
    });

    expect(unwrap(result).id).toBe('repo');
  });

  it('propagates the original network error when there is no HTTP response', async () => {
    const failure = new TypeError('Network unavailable');
    const client = createClient({ baseUrl, fetch: async () => { throw failure; } });
    const read = await getHealth({ client });
    const mutation = await deleteRepository({ client, path: { id: 'repo' } });

    expect(() => unwrap(read)).toThrow(failure);
    expect(() => unwrapVoid(mutation)).toThrow(failure);
  });

  it('propagates a JSON parse error from an otherwise successful response', async () => {
    const client = createClient({
      baseUrl,
      fetch: async () => new Response('{', { headers: { 'Content-Type': 'application/json' } }),
    });
    const result = await getHealth({ client });

    expect(() => unwrap(result)).toThrow(SyntaxError);
  });
});
