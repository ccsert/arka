import { useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Globe, Plus, Search, Trash2, X } from 'lucide-react';
import {
  createRepository,
  deleteRepository,
  listFormats,
  listRepositories,
} from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function RepositoriesPage() {
  const { t } = useI18n();
  const qc = useQueryClient();
  const [formatFilter, setFormatFilter] = useState('');
  const [search, setSearch] = useState('');
  const [dialogOpen, setDialogOpen] = useState(false);

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const repos = useQuery({
    queryKey: ['repositories', formatFilter],
    queryFn: async () =>
      unwrap(await listRepositories({ query: formatFilter ? { format: formatFilter } : undefined })),
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteRepository({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repositories'] }),
  });

  const allRepos = repos.data?.items ?? [];
  const repoList = allRepos.filter((r) => {
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      r.name.toLowerCase().includes(q) ||
      r.format.toLowerCase().includes(q) ||
      r.type.toLowerCase().includes(q)
    );
  });
  const formatList = formats.data?.items ?? [];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('repos.title')}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
            {t('repos.subtitle')}
          </p>
        </div>

        <Dialog.Root open={dialogOpen} onOpenChange={setDialogOpen}>
          <Dialog.Trigger asChild>
            <Button variant="primary">
              <Plus className="h-4 w-4" />
              {t('repos.new')}
            </Button>
          </Dialog.Trigger>
          <CreateRepositoryDialog
            formats={formatList.map((f) => ({ name: f.name, displayName: f.displayName }))}
            existingRepos={allRepos}
            onCreated={() => {
              setDialogOpen(false);
              void qc.invalidateQueries({ queryKey: ['repositories'] });
            }}
          />
        </Dialog.Root>
      </div>

      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setFormatFilter('')}
            className="cursor-pointer rounded-lg border px-3 py-1.5 text-xs font-medium transition-all"
            style={{
              backgroundColor: formatFilter === '' ? 'var(--accent)' : 'var(--bg-surface)',
              borderColor: formatFilter === '' ? 'var(--accent)' : 'var(--border-default)',
              color: formatFilter === '' ? '#ffffff' : 'var(--text-secondary)',
            }}
          >
            {t('common.allFormats')}
          </button>
          {formatList.map((f) => {
            const active = formatFilter === f.name;
            return (
              <button
                key={f.name}
                type="button"
                onClick={() => setFormatFilter(f.name)}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-all"
                style={{
                  backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-surface)',
                  borderColor: active ? 'var(--accent)' : 'var(--border-default)',
                  color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                }}
              >
                <FormatIcon format={f.name} size="sm" />
                <span>{f.displayName}</span>
              </button>
            );
          })}
        </div>

        <TextInput
          value={search}
          onChange={setSearch}
          clearable
          placeholder={t('common.search')}
          leftIcon={<Search className="h-3.5 w-3.5" />}
          className="w-full sm:w-64"
        />
      </div>

      <div className="arka-surface overflow-hidden rounded-xl">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead
              className="border-b text-xs uppercase"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-default)',
                color: 'var(--text-muted)',
              }}
            >
              <tr>
                <th className="px-4 py-3 font-semibold">{t('repos.colName')}</th>
                <th className="px-4 py-3 font-semibold">{t('repos.colType')}</th>
                <th className="px-4 py-3 font-semibold">{t('repos.colAccess')}</th>
                <th className="px-4 py-3 font-semibold">{t('repos.colAssets')}</th>
                <th className="px-4 py-3 font-semibold">{t('repos.colSize')}</th>
                <th className="px-4 py-3 font-semibold">{t('repos.colEndpoint')}</th>
                <th className="px-4 py-3 text-right font-semibold">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {repoList.length === 0 ? (
                <tr>
                  <td
                    colSpan={7}
                    className="px-4 py-12 text-center text-sm"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {t('repos.empty')}
                  </td>
                </tr>
              ) : (
                repoList.map((repo) => (
                  <tr
                    key={repo.id}
                    className="transition-colors hover:bg-blue-500/5"
                    style={{ borderColor: 'var(--border-default)' }}
                  >
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-2.5">
                        <FormatIcon format={repo.format} size="sm" />
                        <div>
                          <Link
                            to={`/repositories/${repo.id}`}
                            className="font-semibold text-blue-600 hover:text-blue-500 dark:text-blue-400"
                          >
                            {repo.name}
                          </Link>
                          <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {repo.format}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <RepoTypeBadge type={repo.type} />
                    </td>
                    <td className="px-4 py-3">
                      <AccessBadge anonymousRead={repo.anonymousRead} />
                    </td>
                    <td className="px-4 py-3 font-medium" style={{ color: 'var(--text-primary)' }}>
                      {repo.assetCount}
                    </td>
                    <td className="px-4 py-3 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {formatBytes(repo.totalBytes)}
                    </td>
                    <td className="px-4 py-3 font-mono text-xs" style={{ color: 'var(--text-secondary)' }}>
                      /repository/{repo.name}/
                    </td>
                    <td className="px-4 py-3 text-right">
                      <button
                        type="button"
                        onClick={() => deleteMut.mutate(repo.id)}
                        className="cursor-pointer rounded-lg p-1.5 transition-colors hover:bg-rose-500/15 hover:text-rose-500"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

function CreateRepositoryDialog({
  formats,
  existingRepos,
  onCreated,
}: {
  formats: { name: string; displayName: string }[];
  existingRepos: { id: string; name: string; format: string; type: string }[];
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState('');
  const [format, setFormat] = useState(formats[0]?.name ?? 'maven');
  const [type, setType] = useState<'hosted' | 'proxy' | 'group'>('hosted');
  const [description, setDescription] = useState('');
  const [anonymousRead, setAnonymousRead] = useState(true);
  const [upstreamUrl, setUpstreamUrl] = useState('');
  const [memberIds, setMemberIds] = useState<string[]>([]);

  const createMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createRepository({
          body: {
            name,
            format,
            type,
            description,
            anonymousRead,
            upstream:
              type === 'proxy'
                ? { url: upstreamUrl, pullThroughPersist: true }
                : undefined,
            memberIds: type === 'group' ? memberIds : undefined,
          },
        }),
      ),
    onSuccess: () => {
      setName('');
      setDescription('');
      setUpstreamUrl('');
      setMemberIds([]);
      onCreated();
    },
  });

  const eligibleMembers = existingRepos.filter((r) => r.format === format && r.type !== 'group');

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    createMut.mutate();
  };

  return (
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/55 backdrop-blur-xs" />
      <Dialog.Content className="arka-elevated fixed top-1/2 left-1/2 z-50 w-full max-w-lg -translate-x-1/2 -translate-y-1/2 rounded-2xl p-6">
        <div className="mb-5 flex items-center justify-between">
          <Dialog.Title className="text-base font-bold" style={{ color: 'var(--text-primary)' }}>
            {t('repos.dialogTitle')}
          </Dialog.Title>
          <Dialog.Close
            className="cursor-pointer rounded-lg p-1.5 transition-colors hover:bg-blue-500/10"
            style={{ color: 'var(--text-muted)' }}
          >
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <AppSelect
              label={t('repos.fieldFormat')}
              value={format}
              onValueChange={(v) => {
                setFormat(v);
                setMemberIds([]);
              }}
              options={formats.map((f) => ({
                value: f.name,
                label: f.displayName,
                icon: <FormatIcon format={f.name} size="sm" />,
              }))}
            />
            <AppSelect
              label={t('repos.fieldType')}
              value={type}
              onValueChange={(v) => {
                if (v === 'hosted' || v === 'proxy' || v === 'group') setType(v);
              }}
              options={[
                { value: 'hosted', label: t('common.hosted') },
                { value: 'proxy', label: t('common.proxy') },
                { value: 'group', label: t('common.group') },
              ]}
            />
          </div>

          <TextInput
            label={t('repos.fieldName')}
            value={name}
            onChange={setName}
            required
            placeholder="maven-releases"
          />

          <TextInput
            label={t('repos.fieldDesc')}
            value={description}
            onChange={setDescription}
            placeholder="..."
          />

          {type === 'proxy' && (
            <TextInput
              label={t('repos.fieldUpstream')}
              type="url"
              value={upstreamUrl}
              onChange={setUpstreamUrl}
              required
              placeholder="https://repo1.maven.org/maven2"
              leftIcon={<Globe className="h-3.5 w-3.5" />}
            />
          )}

          {type === 'group' && (
            <div>
              <label
                className="mb-1.5 block text-xs font-medium"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('repos.fieldMembers')}
              </label>
              <div
                className="max-h-40 space-y-2 overflow-y-auto rounded-xl border p-3"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-default)',
                }}
              >
                {eligibleMembers.length === 0 ? (
                  <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                    {t('repos.noMembers')}
                  </p>
                ) : (
                  eligibleMembers.map((m) => (
                    <AppSwitch
                      key={m.id}
                      checked={memberIds.includes(m.id)}
                      onCheckedChange={(checked) =>
                        setMemberIds((prev) =>
                          checked ? [...prev, m.id] : prev.filter((x) => x !== m.id),
                        )
                      }
                      label={`${m.name} (${m.type})`}
                    />
                  ))
                )}
              </div>
            </div>
          )}

          <div
            className="rounded-xl border p-3"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-default)',
            }}
          >
            <AppSwitch
              checked={anonymousRead}
              onCheckedChange={setAnonymousRead}
              label={t('repos.fieldAnon')}
              description={t('repos.fieldAnonHint')}
            />
          </div>

          {createMut.isError && (
            <div className="rounded-lg border border-rose-500/35 bg-rose-500/12 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">
              {createMut.error.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Dialog.Close asChild>
              <Button type="button" variant="secondary">
                {t('common.cancel')}
              </Button>
            </Dialog.Close>
            <Button type="submit" variant="primary" disabled={createMut.isPending}>
              {createMut.isPending ? t('common.creating') : t('common.create')}
            </Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  );
}
