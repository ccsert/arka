import type { CreateWebhookRequestWritable, UpdateWebhookRequestWritable } from '../client/types.gen';

export interface WebhookHeaderRow {
  key: string;
  value: string;
}

export interface WebhookFormState {
  name: string;
  url: string;
  enabled: boolean;
  events: string[];
  repositoryIds: string[];
  formats: string[];
  secret: string;
  clearSecret: boolean;
  headerRows: WebhookHeaderRow[];
  replaceHeaders: boolean;
  clearHeaders: boolean;
}

export type WebhookFormError =
  | 'missing_name'
  | 'missing_url'
  | 'missing_events'
  | 'invalid_header_row'
  | 'duplicate_header_key'
  | null;

export function normalizeUniqueStrings(values: string[], lowercase = false): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of values) {
    const trimmed = lowercase ? raw.trim().toLowerCase() : raw.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

export function parseHeaderRows(
  rows: WebhookHeaderRow[],
): { headers: Record<string, string>; error: WebhookFormError } {
  const headers: Record<string, string> = {};
  const seenLower = new Set<string>();
  for (const row of rows) {
    const key = row.key.trim();
    const value = row.value.trim();
    if (!key && !value) continue;
    if (!key || !value) {
      return { headers: {}, error: 'invalid_header_row' };
    }
    const lower = key.toLowerCase();
    if (seenLower.has(lower)) {
      return { headers: {}, error: 'duplicate_header_key' };
    }
    seenLower.add(lower);
    headers[key] = value;
  }
  return { headers, error: null };
}

export function validateWebhookForm(form: WebhookFormState, isEdit: boolean): WebhookFormError {
  if (!form.name.trim()) return 'missing_name';
  if (!form.url.trim()) return 'missing_url';
  if (normalizeUniqueStrings(form.events).length === 0) return 'missing_events';
  if (!isEdit || (form.replaceHeaders && !form.clearHeaders)) {
    const parsed = parseHeaderRows(form.headerRows);
    if (parsed.error) return parsed.error;
  }
  return null;
}

export function buildCreateWebhookBody(form: WebhookFormState): CreateWebhookRequestWritable {
  const events = normalizeUniqueStrings(form.events);
  const repositoryIds = normalizeUniqueStrings(form.repositoryIds);
  const formats = normalizeUniqueStrings(form.formats, true);
  const { headers } = parseHeaderRows(form.headerRows);

  const body: CreateWebhookRequestWritable = {
    name: form.name.trim(),
    url: form.url.trim(),
    enabled: form.enabled,
    events,
  };
  if (form.secret.trim()) {
    body.secret = form.secret.trim();
  }
  if (repositoryIds.length > 0) {
    body.repositoryIds = repositoryIds;
  }
  if (formats.length > 0) {
    body.formats = formats;
  }
  if (Object.keys(headers).length > 0) {
    body.headers = headers;
  }
  return body;
}

export function buildUpdateWebhookBody(form: WebhookFormState): UpdateWebhookRequestWritable {
  const body: UpdateWebhookRequestWritable = {
    name: form.name.trim(),
    url: form.url.trim(),
    enabled: form.enabled,
    events: normalizeUniqueStrings(form.events),
    repositoryIds: normalizeUniqueStrings(form.repositoryIds),
    formats: normalizeUniqueStrings(form.formats, true),
  };

  if (form.clearSecret) {
    body.clearSecret = true;
  } else if (form.secret.trim()) {
    body.secret = form.secret.trim();
  }

  if (form.clearHeaders) {
    body.clearHeaders = true;
  } else if (form.replaceHeaders) {
    const { headers } = parseHeaderRows(form.headerRows);
    body.headers = headers;
  }

  return body;
}

export function formatDeliveryPayload(payload: unknown): string {
  if (typeof payload === 'string') {
    try {
      return JSON.stringify(JSON.parse(payload), null, 2);
    } catch {
      return payload;
    }
  }
  try {
    return JSON.stringify(payload ?? {}, null, 2);
  } catch {
    return String(payload ?? '');
  }
}
