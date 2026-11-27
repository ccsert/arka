import { z } from 'zod';

const ProblemDetailsSchema = z.object({
  title: z.string().optional(),
  detail: z.string().optional(),
  message: z.string().optional(),
  error: z.string().optional(),
  code: z.string().optional(),
  requestId: z.string().optional(),
});

export class UploadCanceledError extends Error {
  constructor() {
    super('Upload canceled');
    this.name = 'UploadCanceledError';
  }
}

export class UploadFailedError extends Error {
  readonly status: number;
  readonly requestId?: string;

  constructor(status: number, message: string, requestId?: string) {
    super(message);
    this.name = 'UploadFailedError';
    this.status = status;
    this.requestId = requestId;
  }
}

export function normalizeTargetPath(prefix: string, fileName: string): string {
  const cleanPrefix = prefix.trim().replace(/^\/+/, '').replace(/\/+$/, '');
  const cleanName = fileName.trim().replace(/^\/+/, '');
  if (!cleanPrefix) return cleanName;
  if (!cleanName) return cleanPrefix;
  return `${cleanPrefix}/${cleanName}`;
}

export function encodeRepoPath(targetPath: string): string {
  return targetPath
    .replace(/^\/+/, '')
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/');
}

/**
 * Parses backend Problem Details (RFC 9457) or plain-text responses into a clean,
 * human-readable error message — never exposing raw JSON blobs in the UI.
 */
export function parseUploadError(
  status: number,
  responseText: string,
  headerRequestId?: string | null,
): { message: string; requestId?: string } {
  const trimmed = responseText.trim();
  if (trimmed.startsWith('{')) {
    try {
      const parsedJson: unknown = JSON.parse(trimmed);
      const result = ProblemDetailsSchema.safeParse(parsedJson);
      if (result.success) {
        const msg =
          result.data.detail ||
          result.data.message ||
          result.data.error ||
          result.data.title ||
          `HTTP ${status}`;
        return {
          message: msg,
          requestId: result.data.requestId || headerRequestId || undefined,
        };
      }
    } catch {
      // Not valid JSON; fall through to safe summary
    }
  }
  if (trimmed && !trimmed.startsWith('<') && !trimmed.startsWith('{')) {
    return {
      message: trimmed.slice(0, 240),
      requestId: headerRequestId || undefined,
    };
  }
  return {
    message: `Upload failed (HTTP ${status})`,
    requestId: headerRequestId || undefined,
  };
}

export interface UploadProgressEvent {
  loaded: number;
  total: number;
  percent: number;
}

export function uploadFileWithProgress({
  repoName,
  targetPath,
  file,
  token,
  onProgress,
  onXhr,
}: {
  repoName: string;
  targetPath: string;
  file: File;
  token: string;
  onProgress: (ev: UploadProgressEvent) => void;
  onXhr: (xhr: XMLHttpRequest) => void;
}): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    onXhr(xhr);

    const url = `/repository/${encodeURIComponent(repoName)}/${encodeRepoPath(targetPath)}`;
    xhr.open('PUT', url, true);
    if (token) {
      xhr.setRequestHeader('Authorization', `Bearer ${token}`);
    }

    xhr.upload.onprogress = (e) => {
      const total = e.lengthComputable && e.total > 0 ? e.total : file.size;
      const loaded = Math.min(e.loaded, total || e.loaded);
      const percent = total > 0 ? Math.min(100, Math.round((loaded / total) * 100)) : 0;
      onProgress({ loaded, total, percent });
    };

    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        onProgress({ loaded: file.size, total: file.size, percent: 100 });
        resolve();
        return;
      }
      const parsed = parseUploadError(
        xhr.status,
        xhr.responseText || '',
        xhr.getResponseHeader('X-Request-Id'),
      );
      reject(new UploadFailedError(xhr.status, parsed.message, parsed.requestId));
    };

    xhr.onerror = () => {
      reject(new UploadFailedError(0, 'Network error while uploading file'));
    };

    xhr.onabort = () => {
      reject(new UploadCanceledError());
    };

    xhr.send(file);
  });
}
