import { useRef, useState, type DragEvent } from 'react';
import { FileUp, Paperclip, X } from 'lucide-react';
import { formatBytes } from '../../lib/api';

interface FileDropzoneProps {
  file: File | null;
  onFileChange: (file: File | null) => void;
  placeholder: string;
}

export function FileDropzone({ file, onFileChange, placeholder }: FileDropzoneProps) {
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
        className="hidden"
        onChange={(e) => onFileChange(e.target.files?.[0] ?? null)}
      />
      {file ? (
        <div
          className="flex h-9 items-center justify-between gap-2 rounded-lg border px-3 text-xs"
          style={{
            backgroundColor: 'var(--accent-soft)',
            borderColor: 'var(--accent-border)',
            color: 'var(--text-primary)',
          }}
        >
          <div className="flex min-w-0 items-center gap-2">
            <Paperclip className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
            <span className="truncate font-medium">{file.name}</span>
            <span className="shrink-0 font-mono opacity-70">({formatBytes(file.size)})</span>
          </div>
          <button
            type="button"
            onClick={() => onFileChange(null)}
            className="rounded p-0.5 hover:opacity-75"
            aria-label="Remove file"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      ) : (
        <div
          role="button"
          tabIndex={0}
          onClick={() => inputRef.current?.click()}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') inputRef.current?.click();
          }}
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
          className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-dashed px-3 text-xs transition-colors"
          style={{
            backgroundColor: dragging ? 'var(--accent-soft)' : 'var(--bg-surface)',
            borderColor: dragging ? 'var(--accent)' : 'var(--border-strong)',
            color: 'var(--text-muted)',
          }}
        >
          <FileUp className="h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
          <span className="truncate">{placeholder}</span>
        </div>
      )}
    </div>
  );
}
