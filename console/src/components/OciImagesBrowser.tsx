import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Container, Layers, Terminal } from 'lucide-react';
import { formatBytes } from '../lib/api';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { DependencyExplorer } from './dependencies/DependencyExplorer';
import { directTopology, fetchOciList, fetchOciManifest, parseOciTagPath } from '../lib/ociBrowser';
import { NavigationRow } from './ui/NavigationRow';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { OciTagBatchDelete } from './OciTagBatchDelete';
import { TextInput } from './ui/Input';

export function OciImagesBrowser({
  name, repoId, inspectRepository, selectedPath, onChooseTag, inspector, pullCommand, canDeleteTags,
}: {
  name: string;
  repoId: string;
  inspectRepository?: string;
  selectedPath: string;
  onChooseTag: (path: string) => void;
  inspector: ReactNode;
  pullCommand?: string;
  canDeleteTags?: boolean;
}) {
  const { t } = useI18n();
  const selected = parseOciTagPath(selectedPath);
  const [filter, setFilter] = useState('');
  const [tagFilter, setTagFilter] = useState('');
  const imageQuery = useDebouncedValue(filter.trim(), 280);
  const tagQuery = useDebouncedValue(tagFilter.trim(), 280);
  const [chosen, setChosen] = useState<string | null>(null);
  const image = selected?.image ?? chosen ?? '';
  const tag = selected?.image === image ? selected.tag : '';
  const images = useInfiniteQuery({
    queryKey: ['oci-images', name, imageQuery], initialPageParam: '',
    queryFn: ({ signal, pageParam }) => fetchOciList(name, undefined, pageParam, imageQuery, signal),
    getNextPageParam: (page) => page.next, retry: false,
  });
  const tags = useInfiniteQuery({
    queryKey: ['oci-tags', name, image, tagQuery], initialPageParam: '', enabled: Boolean(image),
    queryFn: ({ signal, pageParam }) => fetchOciList(name, image, pageParam, tagQuery, signal),
    getNextPageParam: (page) => page.next, retry: false,
  });
  const loadedImages = images.data?.pages.flatMap((page) => page.items) ?? [];
  const imageList = image && !imageQuery && !loadedImages.includes(image) ? [image, ...loadedImages] : loadedImages;
  const loadedTags = tags.data?.pages.flatMap((page) => page.items) ?? [];
  const tagList = tag && !tagQuery && !loadedTags.includes(tag) ? [tag, ...loadedTags] : loadedTags;

  const browser = useRef<HTMLDivElement>(null);
  useEffect(() => {
    browser.current?.querySelectorAll('.lin-nav-row[aria-pressed="true"]').forEach((row) => {
      row.scrollIntoView?.({ block: 'nearest' });
    });
  }, [image, tag, imageList.length, tagList.length]);

  return (
    <div ref={browser} className="grid h-full min-h-0 grid-cols-2 grid-rows-[minmax(10rem,46%)_minmax(0,1fr)] gap-px overflow-auto bg-[var(--border-subtle)] md:grid-cols-[minmax(155px,1fr)_minmax(115px,0.75fr)_minmax(300px,2.5fr)] md:grid-rows-1">
      <section aria-label={t('oci.images')} className="min-w-0 overflow-y-auto bg-[var(--bg-surface)] p-2.5 md:p-4">
        <h2 className="mb-2 md:mb-3 flex items-center gap-2 text-sm font-semibold"><Container size={15} />{t('oci.images')}</h2>
        <TextInput value={filter} onChange={setFilter} placeholder={t('oci.searchImages')} aria-label={t('oci.searchImages')} maxLength={255} clearable />
        {images.isPending && <p className="mt-3 text-xs" role="status">{t('common.loading')}</p>}
        {images.isError && <Button type="button" variant="secondary" onClick={() => void images.refetch()}>{t('oci.retryLoad')}</Button>}
        {images.isSuccess && !imageList.length && <p className="mt-3 text-xs">{t('oci.empty')}</p>}
        <ul className="my-2 space-y-1">
          {imageList.map((n) => (
            <li key={n}><NavigationRow aria-pressed={n === image}
              className="items-center px-2 font-medium" title={n}
              onClick={() => { if (n !== image) { setChosen(n); setTagFilter(''); onChooseTag(''); } }}><span className="truncate">{n}</span></NavigationRow></li>
          ))}
        </ul>
        {images.hasNextPage && <Button type="button" variant="secondary" disabled={images.isFetchingNextPage}
          onClick={() => void images.fetchNextPage()}>{t('browser.loadMore')}</Button>}
      </section>
      <section aria-label={t('oci.tags')} className="min-w-0 overflow-y-auto bg-[var(--bg-surface)] p-2.5 md:p-4">
        <h2 className="mb-2 md:mb-3 text-sm font-semibold">{t('oci.tags')}</h2>
        {image && <TextInput value={tagFilter} onChange={setTagFilter} placeholder={t('oci.searchTags')} aria-label={t('oci.searchTags')} maxLength={128} clearable />}
        {!image && <p className="text-xs">{t('oci.chooseImage')}</p>}
        {image && tags.isPending && <p className="text-xs" role="status">{t('common.loading')}</p>}
        {tags.isError && <Button type="button" variant="secondary" onClick={() => void tags.refetch()}>{t('oci.retryLoad')}</Button>}
        {image && tags.isSuccess && !tagList.length && <p className="text-xs">{t('oci.empty')}</p>}
        {canDeleteTags && image ? (
          <OciTagBatchDelete key={image} repo={name} repoId={repoId} image={image} onRemoved={(removed) => {
            if (removed.includes(tag)) onChooseTag('');
          }}>{({ active, selected, limit, toggle, locked }) =>
            <ul className="space-y-1">
              {tagList.map((v) => <li key={v} className="flex min-w-0 items-center gap-1">
                {active && <Button type="button" size="sm" variant={selected.includes(v) ? 'secondary' : 'ghost'}
                  aria-pressed={selected.includes(v)} aria-label={t('oci.batchToggle', { tag: v })}
                  disabled={locked || (!selected.includes(v) && selected.length >= limit)}
                  onClick={() => toggle(v)}>{selected.includes(v) ? '✓' : '○'}</Button>}
                <TagButton value={v} current={tag} choose={() => onChooseTag('manifests/tags/' + image + '/' + v)} />
              </li>)}
            </ul>
          }</OciTagBatchDelete>
        ) : (
          <ul className="space-y-1">{tagList.map((v) => <li key={v}>
            <TagButton value={v} current={tag} choose={() => onChooseTag('manifests/tags/' + image + '/' + v)} />
          </li>)}</ul>
        )}
        {tags.hasNextPage && <Button type="button" variant="secondary" disabled={tags.isFetchingNextPage}
          onClick={() => void tags.fetchNextPage()}>{t('browser.loadMore')}</Button>}
      </section>
      <section aria-label={t('oci.details')} className="col-span-2 md:col-span-1 min-w-0 overflow-y-auto bg-[var(--bg-surface)]">
        {selected ? (
          <>
            {pullCommand && <div className="border-b border-[var(--border-subtle)] px-5 py-3">
              <div className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-[var(--text-secondary)]">
                <Terminal size={13} />{t('oci.pullThisTag')}
              </div>
              <div className="flex items-center gap-2 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-code)] px-2.5 py-1.5">
                <code className="min-w-0 flex-1 break-all text-xs text-[var(--text-code)]">{pullCommand}</code>
                <CopyButton value={pullCommand} title={t('oci.copyPullCommand')} />
              </div>
            </div>}
            <OciManifestDetails repoId={inspectRepository} key={selectedPath} repo={name} image={selected.image} tag={selected.tag} />
            {inspector}
          </>
        ) : <p className="p-6 text-xs text-[var(--text-muted)]">{t('oci.chooseTag')}</p>}
      </section>
    </div>
  );
}

function TagButton({ value, current, choose }: { value: string; current: string; choose: () => void }) {
  return <NavigationRow aria-pressed={value === current}
    title={value} className="items-center px-2 font-mono font-medium" onClick={choose}>
    <span className="truncate">{value}</span>
  </NavigationRow>;
}

function OciManifestDetails({ repo, image, tag, repoId }: { repoId?: string; repo: string; image: string; tag: string }) {
  const { t } = useI18n();
  const [platform, setPlatform] = useState('');
  const manifest = useQuery({
    queryKey: ['oci-manifest', repo, image, tag],
    queryFn: ({ signal }) => fetchOciManifest(repo, image, tag, signal), retry: false,
  });
  const platformManifest = useQuery({
    queryKey: ['oci-manifest', repo, image, platform], enabled: Boolean(platform),
    queryFn: ({ signal }) => fetchOciManifest(repo, image, platform, signal), retry: false,
  });
  const current = platform ? platformManifest.data : manifest.data;
  const layers = current?.layers ?? [];
  return (
    <div className="space-y-2 border-b border-[var(--border-subtle)] px-5 py-3">
      <div className="flex flex-wrap items-baseline gap-2">
        <h2 className="break-all font-mono text-sm font-semibold">{image}:{tag}</h2>
        {manifest.data?.digest && <CopyButton value={manifest.data.digest} title={manifest.data.digest} />}
        {repoId ? <DependencyExplorer source={{ id: repoId, subject: image, name: tag, digest: manifest.data?.digest }} />
          : current && <DependencyExplorer key={current.digest} direct={directTopology(current, platform
            ? manifest.data?.platforms.find((p) => p.digest === platform)?.label ?? image : image + ':' + tag)} />}
      </div>
      {manifest.isPending && <p className="text-xs" role="status">{t('common.loading')}</p>}
      {manifest.isError && <Button type="button" variant="secondary" onClick={() => void manifest.refetch()}>{t('oci.retryLoad')}</Button>}
      {manifest.data?.isIndex && <div className="space-y-2">
        <h3 className="text-xs font-semibold">{t('oci.platforms')}</h3>
        <div className="flex flex-wrap gap-1.5">{manifest.data.platforms.map((d, i) => (
          <Button key={d.digest + ':' + i} type="button" size="sm" variant={d.digest === platform ? 'primary' : 'secondary'}
            aria-pressed={d.digest === platform} onClick={() => setPlatform(d.digest)}>{d.label}</Button>
        ))}</div>
        {manifest.data.otherDescriptors > 0 && <p className="text-xs">{t('oci.otherDescriptors', { count: manifest.data.otherDescriptors })}</p>}
      </div>}
      {Boolean(platform) && platformManifest.isPending && <p className="text-xs" role="status">{t('common.loading')}</p>}
      {platformManifest.isError && <Button type="button" variant="secondary" onClick={() => void platformManifest.refetch()}>{t('oci.retryLoad')}</Button>}
      {layers.length > 0 && <details key={platform} className="rounded border border-[var(--border-subtle)] p-3">
        <summary className="cursor-pointer text-xs font-semibold"><Layers size={13} className="mr-1.5 inline" />{t('oci.layers', { count: layers.length })}</summary>
        <ol className="mt-2 space-y-2">{layers.map((layer, i) => <li key={layer.digest + ':' + i} className="flex gap-2 border-t border-[var(--border-subtle)] pt-2 text-xs">
          <span className="tabular-nums">{i + 1}.</span><code className="min-w-0 flex-1 break-all">{layer.digest}</code>
          <span className="shrink-0 tabular-nums">{formatBytes(layer.size)}</span><CopyButton value={layer.digest} />
        </li>)}</ol>
      </details>}
    </div>
  );
}
