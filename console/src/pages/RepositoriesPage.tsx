import { useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Trash2, X } from 'lucide-react';
import {
  createRepository,
  deleteRepository,
  listFormats,
  listRepositories,
} from '../client/sdk.gen';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';

export function RepositoriesPage() {
  const qc = useQueryClient();
  const [formatFilter, setFormatFilter] = useState('');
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

  const repoList = repos.data?.items ?? [];
  const formatList = formats.data?.items ?? [];

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-zinc-100">Repositories</h1>
          <p className="mt-1 text-sm text-zinc-400">
            Hosted, proxy, and group repositories served under Nexus-compatible{' '}
            <code className="text-zinc-300">/repository/&lt;name&gt;/</code>.
          </p>
        </div>

        <Dialog.Root open={dialogOpen} onOpenChange={setDialogOpen}>
          <Dialog.Trigger asChild>
            <button
              type="button"
              className="inline-flex items-center gap-1.5 rounded-md bg-indigo-500 px-3.5 py-2 text-sm font-medium text-white hover:bg-indigo-400"
            >
              <Plus className="h-4 w-4" />
              New Repository
            </button>
          </Dialog.Trigger>
          <CreateRepositoryDialog
            formats={formatList.map((f) => f.name)}
            existingRepos={repoList}
            onCreated={() => {
              setDialogOpen(false);
              void qc.invalidateQueries({ queryKey: ['repositories'] });
            }}
          />
        </Dialog.Root>
      </div>

      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => setFormatFilter('')}
          className={`rounded-md px-2.5 py-1 text-xs font-medium ${
            formatFilter === ''
              ? 'bg-zinc-800 text-zinc-100'
              : 'text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200'
          }`}
        >
          All Formats
        </button>
        {formatList.map((f) => (
          <button
            key={f.name}
            type="button"
            onClick={() => setFormatFilter(f.name)}
            className={`rounded-md px-2.5 py-1 text-xs font-medium ${
              formatFilter === f.name
                ? 'bg-zinc-800 text-zinc-100'
                : 'text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200'
            }`}
          >
            {f.displayName}
          </button>
        ))}
      </div>

      <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-zinc-800 bg-zinc-900/80 text-xs uppercase text-zinc-400">
            <tr>
              <th className="px-4 py-3 font-medium">Name</th>
              <th className="px-4 py-3 font-medium">Format</th>
              <th className="px-4 py-3 font-medium">Type</th>
              <th className="px-4 py-3 font-medium">Assets</th>
              <th className="px-4 py-3 font-medium">Size</th>
              <th className="px-4 py-3 font-medium">Nexus Endpoint</th>
              <th className="px-4 py-3 text-right font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-zinc-800/70">
            {repoList.length === 0 ? (
              <tr>
                <td colSpan={7} className="px-4 py-10 text-center text-sm text-zinc-500">
                  No repositories yet. Create one to start publishing or proxying artifacts.
                </td>
              </tr>
            ) : (
              repoList.map((repo) => (
                <tr key={repo.id} className="hover:bg-zinc-800/30">
                  <td className="px-4 py-3 font-medium">
                    <Link
                      to={`/repositories/${repo.id}`}
                      className="text-indigo-400 hover:text-indigo-300"
                    >
                      {repo.name}
                    </Link>
                  </td>
                  <td className="px-4 py-3 font-mono text-xs text-zinc-300">{repo.format}</td>
                  <td className="px-4 py-3">
                    <span className="rounded bg-zinc-800 px-2 py-0.5 text-xs capitalize text-zinc-300">
                      {repo.type}
                    </span>
                  </td>
                  <td className="px-4 py-3 text-zinc-300">{repo.assetCount}</td>
                  <td className="px-4 py-3 text-zinc-400">{formatBytes(repo.totalBytes)}</td>
                  <td className="px-4 py-3 font-mono text-xs text-zinc-400">
                    /repository/{repo.name}/
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button
                      type="button"
                      onClick={() => deleteMut.mutate(repo.id)}
                      className="rounded p-1.5 text-zinc-500 hover:bg-red-500/10 hover:text-red-400"
                      title="Delete repository"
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
  );
}

function CreateRepositoryDialog({
  formats,
  existingRepos,
  onCreated,
}: {
  formats: string[];
  existingRepos: { id: string; name: string; format: string; type: string }[];
  onCreated: () => void;
}) {
  const [name, setName] = useState('');
  const [format, setFormat] = useState(formats[0] ?? 'raw');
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
      <Dialog.Overlay className="fixed inset-0 bg-black/70 backdrop-blur-xs" />
      <Dialog.Content className="fixed top-1/2 left-1/2 w-full max-w-lg -translate-x-1/2 -translate-y-1/2 rounded-xl border border-zinc-800 bg-zinc-900 p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <Dialog.Title className="text-base font-semibold text-zinc-100">
            Create Repository
          </Dialog.Title>
          <Dialog.Close className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100">
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-zinc-300">Format</label>
              <select
                value={format}
                onChange={(e) => {
                  setFormat(e.target.value);
                  setMemberIds([]);
                }}
                className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
              >
                {formats.map((f) => (
                  <option key={f} value={f}>
                    {f}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-zinc-300">Type</label>
              <select
                value={type}
                onChange={(e) => {
                  const v = e.target.value;
                  if (v === 'hosted' || v === 'proxy' || v === 'group') setType(v);
                }}
                className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
              >
                <option value="hosted">Hosted</option>
                <option value="proxy">Proxy (Upstream / Pull-Through)</option>
                <option value="group">Group</option>
              </select>
            </div>
          </div>

          <div>
            <label className="mb-1 block text-xs font-medium text-zinc-300">Name</label>
            <input
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
              placeholder="maven-releases"
              className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
            />
          </div>

          <div>
            <label className="mb-1 block text-xs font-medium text-zinc-300">Description</label>
            <input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Optional description"
              className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
            />
          </div>

          {type === 'proxy' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-zinc-300">
                Upstream URL (Maven Central or Legacy Nexus 3)
              </label>
              <input
                type="url"
                value={upstreamUrl}
                onChange={(e) => setUpstreamUrl(e.target.value)}
                required
                placeholder="https://repo1.maven.org/maven2"
                className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
              />
            </div>
          )}

          {type === 'group' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-zinc-300">
                Member Repositories ({format})
              </label>
              <div className="max-h-36 space-y-1.5 overflow-y-auto rounded-md border border-zinc-800 bg-zinc-950 p-2">
                {eligibleMembers.length === 0 ? (
                  <p className="text-xs text-zinc-500">No hosted/proxy {format} repositories yet.</p>
                ) : (
                  eligibleMembers.map((m) => (
                    <label key={m.id} className="flex items-center gap-2 text-xs text-zinc-200">
                      <input
                        type="checkbox"
                        checked={memberIds.includes(m.id)}
                        onChange={(e) =>
                          setMemberIds((prev) =>
                            e.target.checked ? [...prev, m.id] : prev.filter((x) => x !== m.id),
                          )
                        }
                      />
                      <span>{m.name}</span>
                      <span className="text-zinc-500">({m.type})</span>
                    </label>
                  ))
                )}
              </div>
            </div>
          )}

          <label className="flex items-center gap-2 text-xs text-zinc-300">
            <input
              type="checkbox"
              checked={anonymousRead}
              onChange={(e) => setAnonymousRead(e.target.checked)}
            />
            Allow anonymous read access
          </label>

          {createMut.isError && (
            <div className="rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">
              {createMut.error.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Dialog.Close asChild>
              <button
                type="button"
                className="rounded-md border border-zinc-700 px-3.5 py-2 text-xs font-medium text-zinc-300 hover:bg-zinc-800"
              >
                Cancel
              </button>
            </Dialog.Close>
            <button
              type="submit"
              disabled={createMut.isPending}
              className="rounded-md bg-indigo-500 px-3.5 py-2 text-xs font-medium text-white hover:bg-indigo-400 disabled:opacity-50"
            >
              {createMut.isPending ? 'Creating...' : 'Create'}
            </button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  );
}
