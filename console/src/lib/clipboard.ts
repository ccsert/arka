import { ApiError } from './api';

/**
 * Copies text to clipboard using the modern Clipboard API when available in a secure context,
 * with a fallback to a temporary textarea + document.execCommand('copy') for HTTP intranets.
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false;

  if (typeof navigator !== 'undefined' && navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback
    }
  }

  if (typeof document === 'undefined') return false;
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.style.position = 'fixed';
  textarea.style.top = '-9999px';
  textarea.style.left = '-9999px';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);
  textarea.focus();
  textarea.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    document.body.removeChild(textarea);
  }
}

export function extractErrorInfo(err: unknown, fallback = 'Operation failed'): {
  message: string;
  requestId?: string;
} {
  if (err instanceof ApiError) {
    return {
      message: err.message || fallback,
      requestId: err.requestId || undefined,
    };
  }
  if (err instanceof Error) {
    return { message: err.message || fallback };
  }
  if (typeof err === 'string' && err.trim() !== '') {
    return { message: err };
  }
  return { message: fallback };
}
