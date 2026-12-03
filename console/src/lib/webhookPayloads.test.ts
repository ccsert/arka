import { describe, expect, it } from 'vitest';
import {
  buildCreateWebhookBody,
  buildUpdateWebhookBody,
  formatDeliveryPayload,
  validateWebhookForm,
  type WebhookFormState,
} from './webhookPayloads';

function baseForm(overrides: Partial<WebhookFormState> = {}): WebhookFormState {
  return {
    name: 'ci-deploy',
    url: 'https://ci.example.com/hooks/arka',
    enabled: true,
    events: ['asset.published', 'build.promoted'],
    repositoryIds: [],
    formats: [],
    secret: '',
    clearSecret: false,
    headerRows: [],
    replaceHeaders: false,
    clearHeaders: false,
    ...overrides,
  };
}

describe('webhookPayloads', () => {
  it('builds a clean create payload with normalized scopes and headers', () => {
    const body = buildCreateWebhookBody(
      baseForm({
        secret: '  top-secret  ',
        events: [' asset.published ', 'asset.published', 'build.*'],
        repositoryIds: ['repo-1', 'repo-1', 'repo-2'],
        formats: ['OCI', 'npm', 'oci'],
        headerRows: [
          { key: 'Authorization', value: 'Bearer token-1' },
          { key: ' ', value: ' ' },
        ],
      }),
    );

    expect(body).toEqual({
      name: 'ci-deploy',
      url: 'https://ci.example.com/hooks/arka',
      enabled: true,
      secret: 'top-secret',
      events: ['asset.published', 'build.*'],
      repositoryIds: ['repo-1', 'repo-2'],
      formats: ['oci', 'npm'],
      headers: { Authorization: 'Bearer token-1' },
    });
  });

  it('preserves existing secret and headers on edit when omitted', () => {
    const body = buildUpdateWebhookBody(baseForm());
    expect(body.secret).toBeUndefined();
    expect(body.clearSecret).toBeUndefined();
    expect(body.headers).toBeUndefined();
    expect(body.clearHeaders).toBeUndefined();
    expect(body.repositoryIds).toEqual([]);
    expect(body.formats).toEqual([]);
  });

  it('supports explicit secret and header clearing on edit', () => {
    const body = buildUpdateWebhookBody(
      baseForm({
        secret: 'ignored-when-clear',
        clearSecret: true,
        replaceHeaders: true,
        clearHeaders: true,
        headerRows: [{ key: 'X-Env', value: 'prod' }],
      }),
    );
    expect(body.clearSecret).toBe(true);
    expect(body.secret).toBeUndefined();
    expect(body.clearHeaders).toBe(true);
    expect(body.headers).toBeUndefined();
  });

  it('replaces headers on edit only when replaceHeaders is active', () => {
    const body = buildUpdateWebhookBody(
      baseForm({
        replaceHeaders: true,
        headerRows: [{ key: 'X-Api-Key', value: 'key-123' }],
      }),
    );
    expect(body.headers).toEqual({ 'X-Api-Key': 'key-123' });
  });

  it('validates duplicate case-insensitive header keys and incomplete rows', () => {
    expect(
      validateWebhookForm(
        baseForm({
          headerRows: [{ key: 'Authorization', value: '' }],
        }),
        false,
      ),
    ).toBe('invalid_header_row');

    expect(
      validateWebhookForm(
        baseForm({
          headerRows: [
            { key: 'X-Token', value: 'a' },
            { key: 'x-token', value: 'b' },
          ],
        }),
        false,
      ),
    ).toBe('duplicate_header_key');
  });

  it('pretty-prints delivery payloads safely', () => {
    expect(formatDeliveryPayload({ action: 'webhook.ping', outcome: 'success' })).toContain('"webhook.ping"');
    expect(formatDeliveryPayload('{"ok":true}')).toBe('{\n  "ok": true\n}');
  });
});
