import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Download, FileJson, Layers, ShieldCheck } from 'lucide-react';
import { getAssetSbom } from '../client/sdk.gen';
import type { AssetLicenseAssessment, Repository } from '../client/types.gen';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildAssetSbomQueryKey,
  isAssetSbomNotFoundError,
  pickSbomDocument,
  resolveAssetSbomRepositoryId,
  type SbomFormatFilter,
} from '../lib/m4Payloads';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { StatusBadge } from './ui/StatusBadge';
import { AssetLicenseDetails } from './licenses/AssetLicenseDetails';

export function AssetSbomSection({
  assetId,
  filename,
  repo,
  assessmentRepositoryId,
  fallbackLicense,
  sbomCount,
}: {
  assetId: string;
  filename: string;
  repo: Pick<Repository, 'id' | 'type'>;
  assessmentRepositoryId?: string;
  fallbackLicense?: AssetLicenseAssessment;
  sbomCount?: number;
}) {
  const { t } = useI18n();
  const [format, setFormat] = useState<SbomFormatFilter>('cyclonedx');
  const [expanded, setExpanded] = useState(false);
  const repositoryId = assessmentRepositoryId || resolveAssetSbomRepositoryId(repo);
  const shouldFetchSbom =
    Boolean(assetId) &&
    (expanded || Boolean(assessmentRepositoryId) || repo.type === 'group' || sbomCount === undefined || sbomCount > 0);

  const sbomQuery = useQuery({
    queryKey: buildAssetSbomQueryKey(assetId, repositoryId, format),
    enabled: shouldFetchSbom,
    retry: false,
    queryFn: async () =>
      unwrap(
        await getAssetSbom({
          path: { id: assetId },
          query: {
            format,
            repositoryId,
          },
        }),
      ),
  });

  const isNotFound = sbomQuery.isError && isAssetSbomNotFoundError(sbomQuery.error);
  const items = sbomQuery.data?.items ?? [];
  const doc = pickSbomDocument(items, format);
  const assessment = sbomQuery.data?.license ?? (!assessmentRepositoryId ? fallbackLicense : undefined);

  const handleExportJson = () => {
    if (!doc) return;
    const content = JSON.stringify(doc.document, null, 2);
    const blob = new Blob([content], { type: 'application/json;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const base = (filename.split('/').pop() || assetId).replace(/[^a-zA-Z0-9._-]+/g, '_');
    const a = document.createElement('a');
    a.href = url;
    a.download = `${base}.${doc.format}.sbom.json`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  const emptyAssessment = !assessment || (
    !assessment.hasEvidence && assessment.componentCount === 0 && assessment.outcome === 'unknown' &&
    !assessment.violations?.length && !assessment.licenseExpressions?.length
  );
  if (!expanded && !doc && emptyAssessment && (!shouldFetchSbom || sbomQuery.isSuccess || isNotFound)) {
    return (
      <section data-testid="asset-sbom-section" className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs text-[var(--text-muted)] md:px-6">
        <span>{t('sbom.emptyOrRestricted')}</span>
        <Button size="sm" variant="ghost" onClick={() => setExpanded(true)}>{t('sbom.inspectorTitle')}</Button>
      </section>
    );
  }

  return (
    <section
      className="px-4 py-4 md:px-6"
      style={{ borderColor: 'var(--border-subtle)' }}
      data-testid="asset-sbom-section"
    >
      {assessment && <AssetLicenseDetails key={assetId} assessment={assessment} />}
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3
            className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider"
            style={{ color: 'var(--text-muted)' }}
          >
            <FileJson className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
            <span>{t('sbom.inspectorTitle')}</span>
          </h3>
          {(repo.type === 'group' || assessmentRepositoryId) && (
            <StatusBadge tone="info" dot={false} className="text-[10px]">
              {t('sbom.groupContextBadge')}
            </StatusBadge>
          )}
        </div>

        <div className="flex items-center gap-2">
          <div
            className="inline-flex rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
          >
            {(
              [
                { id: 'cyclonedx', label: 'CycloneDX' },
                { id: 'spdx', label: 'SPDX' },
              ] as const
            ).map((opt) => {
              const active = format === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => setFormat(opt.id)}
                  className="h-6 cursor-pointer rounded px-2 text-[11px] font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-surface)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>

          {doc && (
            <Button size="sm" variant="secondary" onClick={handleExportJson}>
              <Download className="h-3.5 w-3.5" />
              {t('sbom.exportJson')}
            </Button>
          )}
        </div>
      </div>

      {sbomQuery.isLoading ? (
        <div className="py-3 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('common.loading')}
        </div>
      ) : sbomQuery.isError && !isNotFound ? (
        <div
          className="rounded-md border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          {sbomQuery.error.message}
        </div>
      ) : !doc || isNotFound ? (
        <div
          className="rounded-md border px-3.5 py-3 text-xs"
          style={{
            borderColor: 'var(--border-subtle)',
            backgroundColor: 'var(--bg-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
            {t('sbom.emptyOrRestricted')}
          </div>
          <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            {t('sbom.emptyOrRestrictedHint')}
          </p>
        </div>
      ) : (
        <div
          className="space-y-3 rounded-md border p-3.5 text-xs"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <StatusBadge tone={doc.source === 'scanner' ? 'info' : 'neutral'} dot={false}>
                {doc.source === 'scanner' ? t('sbom.sourceScanner') : t('sbom.sourceUploaded')}
              </StatusBadge>
              <span
                className="rounded border px-1.5 py-0.5 font-mono text-[11px] font-medium"
                style={{
                  borderColor: 'var(--border-subtle)',
                  backgroundColor: 'var(--bg-surface)',
                  color: 'var(--text-primary)',
                }}
              >
                {doc.format === 'cyclonedx' ? 'CycloneDX' : 'SPDX'} {doc.specVersion}
              </span>
              <span
                className="tabular-nums inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px]"
                style={{
                  borderColor: 'var(--border-subtle)',
                  backgroundColor: 'var(--bg-surface)',
                  color: 'var(--text-secondary)',
                }}
              >
                <Layers className="h-3 w-3 opacity-65" />
                {doc.componentCount.toLocaleString()}
              </span>
            </div>

            {sbomQuery.data && (
              <span
                className="tabular-nums inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px]"
                style={{
                  borderColor: 'var(--border-subtle)',
                  backgroundColor: 'var(--bg-surface)',
                  color: 'var(--text-muted)',
                }}
              >
                <ShieldCheck className="h-3 w-3" style={{ color: 'var(--accent)' }} />
                {t('sec.scanRevBadge', { rev: sbomQuery.data.policyRevision })}
              </span>
            )}
          </div>

          <dl className="grid grid-cols-1 gap-x-6 gap-y-2 sm:grid-cols-2">
            <div>
              <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('sbom.specVersion')}
              </dt>
              <dd className="mt-0.5 font-mono text-[11px]" style={{ color: 'var(--text-primary)' }}>
                {doc.specVersion}
              </dd>
            </div>
            <div>
              <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('sbom.componentCount')}
              </dt>
              <dd className="tabular-nums mt-0.5 font-mono text-[11px] font-medium" style={{ color: 'var(--text-primary)' }}>
                {doc.componentCount.toLocaleString()}
              </dd>
            </div>
            {(doc.scannerEngine || doc.scannerDbVersion) && (
              <div>
                <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('sbom.engineInfo')}
                </dt>
                <dd className="mt-0.5 font-mono text-[11px]" style={{ color: 'var(--text-primary)' }}>
                  {[
                    doc.scannerEngine
                      ? doc.scannerEngineVersion
                        ? `${doc.scannerEngine} ${doc.scannerEngineVersion}`
                        : doc.scannerEngine
                      : '',
                    doc.scannerDbVersion ? `DB ${doc.scannerDbVersion}` : '',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                </dd>
              </div>
            )}
            <div>
              <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('sbom.createdAt')}
              </dt>
              <dd className="tabular-nums mt-0.5 text-[11px]" style={{ color: 'var(--text-primary)' }}>
                {formatDate(doc.createdAt)}
              </dd>
            </div>
          </dl>

          <div
            className="flex items-start justify-between gap-2 rounded border px-2.5 py-2"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
          >
            <div className="min-w-0 flex-1">
              <div className="text-[10px]" style={{ color: 'var(--text-muted)' }}>
                {t('sbom.documentSha256')}
              </div>
              <div className="mt-0.5 break-all font-mono text-[11px]" style={{ color: 'var(--text-primary)' }}>
                {doc.documentSha256}
              </div>
            </div>
            <CopyButton value={doc.documentSha256} />
          </div>
        </div>
      )}
    </section>
  );
}
