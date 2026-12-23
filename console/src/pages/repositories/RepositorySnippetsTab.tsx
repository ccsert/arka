import { RepositoryPanel, repositorySection } from './RepositoryPanel';
import { useState } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useQuery } from '@tanstack/react-query';
import { Check, Copy } from 'lucide-react';
import { getRepositorySnippets } from '../../client/sdk.gen';
import { ErrorState } from '../../components/ui/ErrorState';
import { Button } from '../../components/ui/Button';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { copyToClipboard } from '../../lib/clipboard';
import { useI18n } from '../../lib/i18n';

export function RepositorySnippetsTab({ id, active }: { id: string; active: boolean }) {
  const { t } = useI18n();
  const toast = useToast();
  const [copiedTitle, setCopiedTitle] = useState('');

  const snippetsQuery = useQuery({
    queryKey: ['repository', id, 'snippets'],
    enabled: Boolean(id) && active,
    queryFn: async () => unwrap(await getRepositorySnippets({ path: { id } })),
  });

  const copySnippet = async (title: string, content: string) => {
    const ok = await copyToClipboard(content);
    if (ok) {
      setCopiedTitle(title);
      toast.success(t('common.copied'), { durationMs: 2000 });
      window.setTimeout(() => setCopiedTitle(''), 1500);
    } else {
      toast.error(t('toast.copyFailed'));
    }
  };

  return (
    <Tabs.Content value="snippets" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
      <RepositoryPanel divided>
        {snippetsQuery.isPending && active && <p role="status" className={repositorySection + ' text-xs text-[var(--text-muted)]'}>{t('common.loading')}</p>}
        {snippetsQuery.isError && <div className={repositorySection}><ErrorState error={snippetsQuery.error} onRetry={() => void snippetsQuery.refetch()} /></div>}
        {snippetsQuery.isSuccess && !snippetsQuery.data?.items?.length && <p className={repositorySection + ' text-xs text-[var(--text-muted)]'}>{t('repoDetail.noSnippets')}</p>}
        {(snippetsQuery.data?.items ?? []).map((sn) => (
          <div key={sn.title} className={repositorySection}>
            <div className="flex items-start justify-between gap-2">
              <div>
                <div className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {sn.title}
                </div>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {sn.description}
                </p>
              </div>
              <Button size="sm" variant="secondary" onClick={() => void copySnippet(sn.title, sn.content)}>
                {copiedTitle === sn.title ? (
                  <>
                    <Check className="h-3.5 w-3.5" style={{ color: 'var(--status-success-text)' }} />
                    {t('common.copied')}
                  </>
                ) : (
                  <>
                    <Copy className="h-3.5 w-3.5" />
                    {t('common.copy')}
                  </>
                )}
              </Button>
            </div>
            <pre
              className="mt-3 whitespace-pre-wrap [overflow-wrap:anywhere] rounded-md border p-3.5 font-mono text-xs leading-relaxed"
              style={{
                backgroundColor: 'var(--bg-code)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-code)',
              }}
            >
              {sn.content}
            </pre>
          </div>
        ))}
      </RepositoryPanel>
    </Tabs.Content>
  );
}
