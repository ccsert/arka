import { useState } from 'react';
import { Bookmark } from 'lucide-react';
import type { Repository } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { useToast } from '../components/ui/Toast';
import { formatBytes } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { readPresets, type ReviewPreset } from '../lib/reviewSelection';

export function AssetReviewPresets({ userId, current, repos, apply }: {
  userId: string; current: Omit<ReviewPreset, 'name'>; repos: Repository[]; apply: (preset: ReviewPreset) => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const storage = 'arka.review.filters.' + userId;
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const [presets, setPresets] = useState<ReviewPreset[]>([]);
  const load = () => {
    try {
      setPresets(readPresets(localStorage.getItem(storage)));
      setName('');
      setOpen(true);
    } catch { toast.error(t('reports.saveError')); }
  };
  const persist = (next: ReviewPreset[]) => {
    try {
      localStorage.setItem(storage, JSON.stringify(next));
      setPresets(next);
      setName('');
    } catch { toast.error(t('reports.saveError')); }
  };
  const exists = presets.some((p) => p.name === name.trim());
  return <>
    <Button size="sm" variant="secondary" onClick={load}><Bookmark className="size-3.5" />{t('review.presets')}</Button>
    <Modal open={open} onOpenChange={setOpen} title={t('review.presets')} description={t('review.local')} size="lg">
      <div className="flex flex-wrap items-center gap-2">
        <TextInput className="min-w-0 flex-1" inputLabel={t('review.name')} placeholder={t('review.name')}
          maxLength={64} value={name} onChange={setName} />
        <Button size="sm" disabled={!name.trim() || exists}
          onClick={() => persist([{ ...current, name: name.trim() }, ...presets])}>{t('review.save')}</Button>
      </div>
      {exists && <p role="status" className="mt-2 text-xs">{t('review.exists')}</p>}
      <div className="mt-3 divide-y divide-[var(--border-subtle)] text-xs">
        {presets.map((p) => {
          const repo = p.repo === 'all' ? t('review.all') : repos.find((r) => r.id === p.repo)?.name;
          return <div key={p.name} className="flex items-center gap-2 py-3">
            <div className="min-w-0 flex-1 space-y-1 break-all">
              <p className="font-medium">{p.name}</p>
              <p className="text-[var(--text-secondary)]">
                {[t(`review.${p.view}`), repo ?? t('review.missing'), p.search,
                  p.view === 'idle' && t('review.days', { n: p.duration }),
                  p.view === 'large' && p.size !== '0' && '≥ ' + formatBytes(Number(p.size) * 1048576)].filter(Boolean).join(' · ')}
              </p>
            </div>
            <Button size="sm" variant="secondary" disabled={!repo}
              onClick={() => { apply(p); setOpen(false); }}>{t('review.use')}</Button>
            <Button size="sm" variant="ghost" onClick={() => persist(presets.filter((x) => x.name !== p.name))}>{t('common.delete')}</Button>
          </div>;
        })}
      </div>
    </Modal>
  </>;
}
