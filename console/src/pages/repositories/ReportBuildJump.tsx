import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { listRepositoryReports } from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { TextInput } from '../../components/ui/Input';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { reportBuild } from '../../lib/reportPreferences';

export function ReportBuildJump({ id, path, show, compare }: { id: string; path: string; show: (path: string) => void; compare: (path: string) => void }) {
  const { t } = useI18n();
  const build = reportBuild(path);
  const [value, setValue] = useState('');
  const jump = useMutation({
    mutationFn: async (target: string) => {
      const reports = unwrap(await listRepositoryReports({ path: { id }, query: { paths: [target] } }));
      return reports.items?.find((item) => item.path === target && item.previewable);
    },
  });
  if (!build) return null;
  const disabled = jump.isPending || !/^\d+$/.test(value) || value === build.number;
  const choose = (open: (path: string) => void) => jump.mutate(build.pathFor(value), {
    onSuccess: (item) => { if (item) open(item.path); },
  });
  return <div className="mb-3 flex flex-wrap items-center gap-2 text-xs">
    <span>{t('reports.build', { n: build.number })}</span>
    <TextInput className="w-36" value={value} onChange={(v) => { setValue(v); jump.reset(); }} maxLength={24}
      disabled={jump.isPending} inputLabel={t('reports.number')} placeholder={t('reports.number')} />
    <Button size="sm" variant="secondary" disabled={disabled} onClick={() => choose(show)}>{t('reports.jump')}</Button>
    <Button size="sm" variant="secondary" disabled={disabled} onClick={() => choose(compare)}>{t('reports.compare')}</Button>
    {jump.isSuccess && !jump.data && <span role="status">{t('reports.unavailable')}</span>}
    {jump.isError && <ErrorState compact error={jump.error} />}
  </div>;
}
