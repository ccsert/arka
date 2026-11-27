import { useState } from 'react';
import { ArrowDown, ArrowUp, GripVertical, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { RepoTypeBadge } from './FormatIcon';
import { AppSelect } from './Select';

export interface EligibleMemberRepo {
  id: string;
  name: string;
  type: string;
}

export function GroupMemberOrderEditor({
  eligibleMembers,
  memberIds,
  onChange,
  disabled = false,
}: {
  eligibleMembers: EligibleMemberRepo[];
  memberIds: string[];
  onChange: (next: string[]) => void;
  disabled?: boolean;
}) {
  const { t } = useI18n();
  const [dragIdx, setDragIdx] = useState<number | null>(null);
  const [addValue, setAddValue] = useState('');

  const byId = new Map(eligibleMembers.map((m) => [m.id, m]));
  const available = eligibleMembers.filter((m) => !memberIds.includes(m.id));

  const move = (from: number, to: number) => {
    if (to < 0 || to >= memberIds.length || from === to) return;
    const next = [...memberIds];
    const [item] = next.splice(from, 1);
    if (!item) return;
    next.splice(to, 0, item);
    onChange(next);
  };

  const remove = (id: string) => {
    onChange(memberIds.filter((x) => x !== id));
  };

  const add = (id: string) => {
    if (!id || memberIds.includes(id)) return;
    onChange([...memberIds, id]);
    setAddValue('');
  };

  return (
    <div className="space-y-2.5">
      {memberIds.length === 0 ? (
        <div
          className="rounded-md border border-dashed px-3 py-4 text-center text-xs"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-muted)',
          }}
        >
          {eligibleMembers.length === 0 ? t('repos.noMembers') : t('repos.groupEmptyHint')}
        </div>
      ) : (
        <div
          className="divide-y rounded-md border"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          {memberIds.map((id, idx) => {
            const member = byId.get(id);
            return (
              <div
                key={id}
                draggable={!disabled}
                onDragStart={() => setDragIdx(idx)}
                onDragOver={(e) => e.preventDefault()}
                onDrop={() => {
                  if (dragIdx !== null && dragIdx !== idx) {
                    move(dragIdx, idx);
                  }
                  setDragIdx(null);
                }}
                onDragEnd={() => setDragIdx(null)}
                className="flex items-center justify-between gap-2 px-2.5 py-2 text-xs transition-colors"
                style={{
                  borderColor: 'var(--border-subtle)',
                  backgroundColor: dragIdx === idx ? 'var(--bg-active)' : undefined,
                }}
              >
                <div className="flex min-w-0 items-center gap-2">
                  <GripVertical
                    className="h-3.5 w-3.5 shrink-0 cursor-grab opacity-50"
                    style={{ color: 'var(--text-muted)' }}
                  />
                  <span
                    className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded font-mono text-[10px] font-semibold"
                    style={{
                      backgroundColor: 'var(--bg-surface)',
                      color: 'var(--accent-text)',
                      border: '1px solid var(--border-subtle)',
                    }}
                  >
                    {idx + 1}
                  </span>
                  <span className="truncate font-medium" style={{ color: 'var(--text-primary)' }}>
                    {member?.name ?? id.slice(0, 8)}
                  </span>
                  {member && <RepoTypeBadge type={member.type} />}
                </div>

                <div className="flex shrink-0 items-center gap-0.5">
                  <button
                    type="button"
                    disabled={disabled || idx === 0}
                    onClick={() => move(idx, idx - 1)}
                    title={t('repos.moveUp')}
                    className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)] disabled:cursor-not-allowed disabled:opacity-30"
                    style={{ color: 'var(--text-secondary)' }}
                  >
                    <ArrowUp className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={disabled || idx === memberIds.length - 1}
                    onClick={() => move(idx, idx + 1)}
                    title={t('repos.moveDown')}
                    aria-label={t('repos.moveDown')}
                    className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)] disabled:cursor-not-allowed disabled:opacity-30"
                    style={{ color: 'var(--text-secondary)' }}
                  >
                    <ArrowDown className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={disabled}
                    onClick={() => remove(id)}
                    title={t('common.delete')}
                    aria-label={t('common.delete')}
                    className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] disabled:cursor-not-allowed disabled:opacity-30"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {available.length > 0 && (
        <AppSelect
          value={addValue}
          onValueChange={add}
          disabled={disabled}
          placeholder={t('repos.addMemberPlaceholder')}
          options={available.map((m) => ({
            value: m.id,
            label: m.name,
            description:
              m.type === 'hosted'
                ? t('common.hosted')
                : m.type === 'proxy'
                  ? t('common.proxy')
                  : m.type === 'group'
                    ? t('common.group')
                    : m.type,
          }))}
        />
      )}
    </div>
  );
}
