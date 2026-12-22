import { z } from 'zod';
import { client } from '../client/client.gen';

const TOKEN_KEY = 'arka_session_token';

const ProblemSchema = z.object({
  type: z.string().optional(),
  title: z.string().optional(),
  status: z.number().optional(),
  code: z.string().optional(),
  detail: z.string().optional(),
  requestId: z.string().optional(),
  references: z.array(z.string()).nullable().optional(),
});

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly requestId: string;
  readonly references: string[];

  constructor(
    status: number,
    code: string,
    detail: string,
    requestId = '',
    references: string[] = [],
  ) {
    super(detail);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.requestId = requestId;
    this.references = references;
  }
}

export function getStoredToken(): string {
  if (typeof localStorage === 'undefined') return '';
  return localStorage.getItem(TOKEN_KEY) ?? '';
}

export function setStoredToken(token: string | null): void {
  if (typeof localStorage !== 'undefined') {
    if (token) {
      localStorage.setItem(TOKEN_KEY, token);
    } else {
      localStorage.removeItem(TOKEN_KEY);
    }
  }
  configureClient();
}

export function configureClient(): void {
  const token = getStoredToken();
  client.setConfig({
    baseUrl: '',
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  });
}

configureClient();

function requireSuccessfulResponse(error: unknown, response?: Response): Response {
  if (!response) {
    throw error instanceof Error ? error : new Error(undefined, { cause: error });
  }
  if (response.ok) {
    if (error === undefined) return response;
    if (error instanceof Error) throw error;
  }

  const requestId = response.headers.get('X-Request-Id') ?? '';
  const parsed = ProblemSchema.safeParse(error);
  if (parsed.success && parsed.data.detail) {
    throw new ApiError(
      parsed.data.status ?? response.status,
      parsed.data.code ?? 'api_error',
      parsed.data.detail,
      parsed.data.requestId ?? requestId,
      parsed.data.references ?? [],
    );
  }
  throw new ApiError(
    response.status,
    'http_error',
    `Request failed with HTTP ${response.status}`,
    requestId,
  );
}

/**
 * Sound unwrap helper: validates response presence and decodes RFC 9457 Problem Details via Zod.
 * Never silently returns `undefined as T`.
 */
export function unwrap<TData>(result: {
  data?: TData;
  error?: unknown;
  response?: Response;
}): TData {
  const response = requireSuccessfulResponse(result.error, result.response);
  if (result.data === undefined) {
    throw new ApiError(response.status, 'empty_response', 'Expected JSON response body');
  }
  return result.data;
}

export function unwrapVoid(result: { error?: unknown; response?: Response }): void {
  requireSuccessfulResponse(result.error, result.response);
}

export function formatBytes(bytes: number): string {
  if (bytes <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const exp = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const val = bytes / Math.pow(1024, exp);
  const unit = units[exp] ?? 'B';
  return `${val < 10 && exp > 0 ? val.toFixed(1) : Math.round(val)} ${unit}`;
}

export function formatCount(value: number): string {
  return value.toLocaleString();
}

export function formatDate(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const savedLocale =
    typeof localStorage !== 'undefined' ? localStorage.getItem('arka_locale') : null;
  const locale = savedLocale === 'en-US' ? 'en-US' : 'zh-CN';
  if (locale === 'zh-CN') {
    const pad = (n: number) => String(n).padStart(2, '0');
    return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  }
  return d.toLocaleString('en-US', {
    year: 'numeric',
    month: 'short',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}
