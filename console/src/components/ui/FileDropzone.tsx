import { useRef, useState, type DragEvent } from 'react';
import { FileUp, Paperclip, X } from 'lucide-react';
import { formatBytes } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

interface FileDropzoneProps {
  file: File | null;
  onFileChange: (file: File | null) => void;
  placeholder: string;
  accept?: string;
}

export function FileDropzone({ file, onFileChange, placeholder, accept }: FileDropzoneProps) {
  const { t } = useI18n();
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [dragging, setDragging] = useState(false);

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragging(false);
    const dropped = e.dataTransfer.files?.[0];
    if (dropped) onFileChange(dropped);
  };

  return (
    <div>
      <input
        ref={inputRef}
        type="file"
        accept={accept}
        className="hidden"
        onChange={(e) => onFileChange(e.target.files?.[0] ?? null)}
      />
      {file ? (
        <div
          className="flex h-8 items-center justify-between gap-2 rounded-md border px-2.5 text-xs"
          style={{
            backgroundColor: 'var(--accent-soft)',
            borderColor: 'var(--accent)',
            color: 'var(--text-primary)',
          }}
        >
          <div className="flex min-w-0 items-center gap-1.5">
            <Paperclip className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
            <span className="truncate font-medium">{file.name}</span>
            <span className="tabular-nums shrink-0 font-mono text-[11px] opacity-75">
              {formatBytes(file.size)}
            </span>
          </div>
          <button
            type="button"
            onClick={() => onFileChange(null)}
            className="cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)]"
            aria-label={t('common.removeFile')}
            title={t('common.removeFile')}
          >
            <X className="h-3 w-3" />
          </button>
        </div>
      ) : (
        <div
          role="button"
          tabIndex={0}
          onClick={() => inputRef.current?.click()}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              inputRef.current?.click();
            }
          }}
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
          className="flex h-8 cursor-pointer items-center gap-2 rounded-md border border-dashed px-2.5 text-xs transition-colors hover:border-[var(--border-hover)] hover:bg-[var(--bg-hover)]"
          style={{
            backgroundColor: dragging ? 'var(--accent-soft)' : 'var(--bg-surface)',
            borderColor: dragging ? 'var(--accent)' : 'var(--border-strong)',
            color: 'var(--text-muted)',
          }}
        >
          <FileUp className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-secondary)' }} />
          <span className="truncate">{placeholder}</span>
        </div>
      )}
    </div>
  );
}
