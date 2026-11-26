import { Fragment, useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  ScanSearch,
  ShieldAlert,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import {
  attachAssetSignature,
  createQuarantineAllowlist,
  deleteAssetSbom,
  deleteAssetSignature,
  deleteQuarantineAllowlist,
  getRepositorySecurityPolicy,
  listAssetSignatures,
  listQuarantineAllowlists,
  listRepositorySboms,
  listRepositoryScans,
  triggerRepositoryScan,
  upsertAssetSbom,
  upsertRepositorySecurityPolicy,
} from '../client/sdk.gen';
import type { Asset, VulnerabilityFinding, VulnerabilityScan } from '../client/types.gen';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

interface RepositorySecurityTabProps {
  repoId: string;
  repoType: 'hosted' | 'proxy' | 'group';
  canAdmin: boolean;
  assets: Asset[];
}

const SEVERITY_BADGE: Record<VulnerabilityFinding['severity'], string> = {
  critical: 'border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400',
  high: 'border-amber-500/35 bg-amber-500/12 text-amber-700 dark:text-amber-400',
  medium: 'border-sky-500/35 bg-sky-500/12 text-sky-700 dark:text-sky-400',
  low: 'border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)]',
  unknown: 'border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-muted)]',
};

const SCAN_STATUS_DOT: Record<VulnerabilityScan['status'], string> = {
  pending: '#3b82f6',
  running: '#f59e0b',
  completed: '#10b981',
  failed: '#f43f5e',
};

export function RepositorySecurityTab({ repoId, repoType, canAdmin, assets }: RepositorySecurityTabProps) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const isGroup = repoType === 'group';
  const canEditPolicy = canAdmin && !isGroup;

  // Policy form state
  const [scanOnPublish, setScanOnPublish] = useState(false);
  const [quarantineEnabled, setQuarantineEnabled] = useState(false);
  const [blockSeverity, setBlockSeverity] = useState<'critical' | 'high' | 'medium' | 'low'>('critical');
  const [blockUnscanned, setBlockUnscanned] = useState(false);
  const [requireSignature, setRequireSignature] = useState(false);
  const [scannerDriver, setScannerDriver] = useState<'builtin' | 'trivy' | 'grype'>('builtin');
  const [policySaved, setPolicySaved] = useState(false);

  // Trigger scan state
  const [scanPath, setScanPath] = useState('');
  const [scanDriver, setScanDriver] = useState<'builtin' | 'trivy' | 'grype'>('builtin');
  const [expandedScanId, setExpandedScanId] = useState('');

  // Allowlist form state
  const [allowCve, setAllowCve] = useState('');
  const [allowPath, setAllowPath] = useState('');
  const [allowSha, setAllowSha] = useState('');
  const [allowReason, setAllowReason] = useState('');

  // SBOM form state
  const [sbomPath, setSbomPath] = useState('');
  const [sbomFormat, setSbomFormat] = useState<'spdx' | 'cyclonedx'>('spdx');
  const [sbomJson, setSbomJson] = useState('');
  const [sbomParseErr, setSbomParseErr] = useState('');

  // Signature form state
  const [sigPath, setSigPath] = useState('');
  const [sigScheme, setSigScheme] = useState<'cosign' | 'sigstore' | 'pgp'>('cosign');
  const [sigKeyId, setSigKeyId] = useState('');
  const [sigPubKey, setSigPubKey] = useState('');
  const [sigValue, setSigValue] = useState('');
  const [sigPayloadJson, setSigPayloadJson] = useState('');
  const [sigParseErr, setSigParseErr] = useState('');

  const policyQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'policy'],
    enabled: Boolean(repoId),
    queryFn: async () => unwrap(await getRepositorySecurityPolicy({ path: { id: repoId } })),
  });

  const scansQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'scans'],
    enabled: Boolean(repoId),
    queryFn: async () => unwrap(await listRepositoryScans({ path: { id: repoId }, query: { limit: 100 } })),
  });

  const allowlistsQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'allowlists'],
    enabled: Boolean(repoId) && canAdmin,
    queryFn: async () => unwrap(await listQuarantineAllowlists({ path: { id: repoId } })),
  });

  const sbomsQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'sboms'],
    enabled: Boolean(repoId),
    queryFn: async () => unwrap(await listRepositorySboms({ path: { id: repoId } })),
  });

  const sigsQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'signatures'],
    enabled: Boolean(repoId),
    queryFn: async () => unwrap(await listAssetSignatures({ path: { id: repoId } })),
  });

  useEffect(() => {
    const p = policyQuery.data;
    if (!p) return;
    setScanOnPublish(p.scanOnPublish);
    setQuarantineEnabled(p.quarantineEnabled);
    setBlockSeverity(p.blockSeverity);
    setBlockUnscanned(p.blockUnscanned);
    setRequireSignature(p.requireSignature);
    setScannerDriver(p.scannerDriver);
    setScanDriver(p.scannerDriver);
  }, [policyQuery.data]);

  const savePolicyMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertRepositorySecurityPolicy({
          path: { id: repoId },
          body: {
            scanOnPublish,
            quarantineEnabled,
            blockSeverity,
            blockUnscanned,
            requireSignature,
            scannerDriver,
          },
        }),
      ),
    onSuccess: () => {
      setPolicySaved(true);
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'policy'] });
      setTimeout(() => setPolicySaved(false), 2000);
    },
  });

  const triggerScanMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await triggerRepositoryScan({
          path: { id: repoId },
          body: {
            assetPath: scanPath.trim(),
            scanner: scanDriver,
          },
        }),
      ),
    onSuccess: () => {
      setScanPath('');
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'scans'] });
    },
  });

  const createAllowMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createQuarantineAllowlist({
          path: { id: repoId },
          body: {
            ...(allowCve.trim() ? { cveId: allowCve.trim() } : {}),
            ...(allowPath.trim() ? { assetPath: allowPath.trim() } : {}),
            ...(allowSha.trim() ? { sha256: allowSha.trim() } : {}),
            reason: allowReason.trim(),
          },
        }),
      ),
    onSuccess: () => {
      setAllowCve('');
      setAllowPath('');
      setAllowSha('');
      setAllowReason('');
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'allowlists'] });
    },
  });

  const deleteAllowMut = useMutation({
    mutationFn: async (allowlistId: string) =>
      unwrapVoid(await deleteQuarantineAllowlist({ path: { id: repoId, allowlistId } })),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'allowlists'] }),
  });

  const upsertSbomMut = useMutation({
    mutationFn: async (document: unknown) =>
      unwrap(
        await upsertAssetSbom({
          path: { id: repoId },
          body: {
            assetPath: sbomPath.trim(),
            format: sbomFormat,
            document,
          },
        }),
      ),
    onSuccess: () => {
      setSbomPath('');
      setSbomJson('');
      setSbomParseErr('');
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'sboms'] });
    },
  });

  const deleteSbomMut = useMutation({
    mutationFn: async (sbomId: string) =>
      unwrapVoid(await deleteAssetSbom({ path: { id: repoId, sbomId } })),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'sboms'] }),
  });

  const attachSigMut = useMutation({
    mutationFn: async (parsedPayload: unknown | undefined) =>
      unwrap(
        await attachAssetSignature({
          path: { id: repoId },
          body: {
            assetPath: sigPath.trim(),
            scheme: sigScheme,
            ...(sigKeyId.trim() ? { keyId: sigKeyId.trim() } : {}),
            ...(sigPubKey.trim() ? { publicKeyPem: sigPubKey.trim() } : {}),
            ...(sigValue.trim() ? { signature: sigValue.trim() } : {}),
            ...(parsedPayload !== undefined ? { payload: parsedPayload } : {}),
          },
        }),
      ),
    onSuccess: () => {
      setSigPath('');
      setSigKeyId('');
      setSigPubKey('');
      setSigValue('');
      setSigPayloadJson('');
      setSigParseErr('');
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'signatures'] });
    },
  });

  const deleteSigMut = useMutation({
    mutationFn: async (signatureId: string) =>
      unwrapVoid(await deleteAssetSignature({ path: { id: repoId, signatureId } })),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'signatures'] }),
  });

  const handleSavePolicy = (e: FormEvent) => {
    e.preventDefault();
    savePolicyMut.mutate();
  };

  const handleTriggerScan = (e: FormEvent) => {
    e.preventDefault();
    if (!scanPath.trim()) return;
    triggerScanMut.mutate();
  };

  const handleCreateAllow = (e: FormEvent) => {
    e.preventDefault();
    if (!allowReason.trim() || (!allowCve.trim() && !allowPath.trim() && !allowSha.trim())) return;
    createAllowMut.mutate();
  };

  const handleAttachSbom = (e: FormEvent) => {
    e.preventDefault();
    if (!sbomPath.trim() || !sbomJson.trim()) return;
    try {
      const parsed: unknown = JSON.parse(sbomJson);
      setSbomParseErr('');
      upsertSbomMut.mutate(parsed);
    } catch (err) {
      setSbomParseErr(err instanceof Error ? err.message : 'Invalid JSON');
    }
  };

  const handleAttachSig = (e: FormEvent) => {
    e.preventDefault();
    if (!sigPath.trim()) return;
    let parsedPayload: unknown = undefined;
    if (sigPayloadJson.trim()) {
      try {
        parsedPayload = JSON.parse(sigPayloadJson);
        setSigParseErr('');
      } catch (err) {
        setSigParseErr(err instanceof Error ? err.message : 'Invalid JSON');
        return;
      }
    }
    attachSigMut.mutate(parsedPayload);
  };

  const firstAssetPath = assets[0]?.path ?? '';

  return (
    <div>
      {/* 1. Security & Quarantine Policy */}
      <section className="border-b px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
        <form onSubmit={handleSavePolicy} className="max-w-4xl space-y-4">
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
              {t('sec.policyTitle')}
            </div>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('sec.policyHint')}
            </p>
          </div>

          {isGroup && (
            <div
              className="rounded-md border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              {t('sec.groupPolicyNote')}
            </div>
          )}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <AppSwitch
              checked={scanOnPublish}
              onCheckedChange={setScanOnPublish}
              disabled={!canEditPolicy}
              label={t('sec.scanOnPublish')}
              description={t('sec.scanOnPublishHint')}
            />
            <AppSwitch
              checked={quarantineEnabled}
              onCheckedChange={setQuarantineEnabled}
              disabled={!canEditPolicy}
              label={t('sec.quarantineEnabled')}
              description={t('sec.quarantineEnabledHint')}
            />
            <AppSwitch
              checked={blockUnscanned}
              onCheckedChange={setBlockUnscanned}
              disabled={!canEditPolicy}
              label={t('sec.blockUnscanned')}
              description={t('sec.blockUnscannedHint')}
            />
            <AppSwitch
              checked={requireSignature}
              onCheckedChange={setRequireSignature}
              disabled={!canEditPolicy}
              label={t('sec.requireSignature')}
              description={t('sec.requireSignatureHint')}
            />
          </div>

          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-12">
            <AppSelect
              label={t('sec.blockSeverity')}
              value={blockSeverity}
              onValueChange={(v) => {
                if (v === 'critical' || v === 'high' || v === 'medium' || v === 'low') {
                  setBlockSeverity(v);
                }
              }}
              disabled={!canEditPolicy}
              options={[
                { value: 'critical', label: 'CRITICAL' },
                { value: 'high', label: 'HIGH+' },
                { value: 'medium', label: 'MEDIUM+' },
                { value: 'low', label: 'LOW+' },
              ]}
              className="sm:col-span-4"
            />
            <AppSelect
              label={t('sec.scannerDriver')}
              value={scannerDriver}
              onValueChange={(v) => {
                if (v === 'builtin' || v === 'trivy' || v === 'grype') {
                  setScannerDriver(v);
                }
              }}
              disabled={!canEditPolicy}
              options={[
                { value: 'builtin', label: 'Built-in (Deterministic / SBOM)' },
                { value: 'trivy', label: 'Trivy CLI' },
                { value: 'grype', label: 'Grype CLI' },
              ]}
              className="sm:col-span-4"
            />
            {canEditPolicy && (
              <div className="flex items-center gap-2.5 sm:col-span-4">
                <Button type="submit" variant="primary" disabled={savePolicyMut.isPending}>
                  {savePolicyMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
                {policySaved && (
                  <span className="inline-flex items-center gap-1 text-xs text-emerald-600 dark:text-emerald-400">
                    <Check className="h-3.5 w-3.5" />
                    {t('sec.policySaved')}
                  </span>
                )}
              </div>
            )}
          </div>

          {savePolicyMut.isError && (
            <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
              {savePolicyMut.error.message}
            </div>
          )}
        </form>
      </section>

      {/* 2. Vulnerability Scans & CVE Findings */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('sec.scansTitle')} ({scansQuery.data?.total ?? 0})
        </div>

        {canAdmin && (
          <form
            onSubmit={handleTriggerScan}
            className="grid grid-cols-1 items-end gap-2.5 border-b px-6 py-4 md:grid-cols-12"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <TextInput
              label={t('sec.triggerPath')}
              value={scanPath}
              onChange={setScanPath}
              required
              placeholder={firstAssetPath || t('sec.triggerPathPlaceholder')}
              leftIcon={<ScanSearch className="h-3.5 w-3.5" />}
              className="md:col-span-7"
            />
            <AppSelect
              label={t('sec.triggerScanner')}
              value={scanDriver}
              onValueChange={(v) => {
                if (v === 'builtin' || v === 'trivy' || v === 'grype') setScanDriver(v);
              }}
              options={[
                { value: 'builtin', label: 'builtin' },
                { value: 'trivy', label: 'trivy' },
                { value: 'grype', label: 'grype' },
              ]}
              className="md:col-span-3"
            />
            <div className="md:col-span-2">
              <Button
                type="submit"
                variant="primary"
                disabled={!scanPath.trim() || triggerScanMut.isPending}
                className="w-full"
              >
                {triggerScanMut.isPending ? t('sec.triggering') : t('sec.triggerBtn')}
              </Button>
            </div>
            {triggerScanMut.isError && (
              <div className="text-xs text-rose-600 dark:text-rose-400 md:col-span-12">
                {triggerScanMut.error.message}
              </div>
            )}
          </form>
        )}

        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="w-8 px-4 py-2.5" />
              <th className="px-2 py-2.5">Asset</th>
              <th className="px-4 py-2.5">Scanner</th>
              <th className="px-4 py-2.5">Status</th>
              <th className="px-4 py-2.5">Summary</th>
              <th className="px-6 py-2.5">Scanned</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(scansQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td colSpan={6} className="px-6 py-8 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.scansEmpty')}
                </td>
              </tr>
            ) : (
              (scansQuery.data?.items ?? []).map((scan) => {
                const expanded = expandedScanId === scan.id;
                const findings = scan.findings ?? [];
                const totalVulns =
                  scan.criticalCount + scan.highCount + scan.mediumCount + scan.lowCount + scan.unknownCount;
                return (
                  <Fragment key={scan.id}>
                    <tr
                      className="lin-row cursor-pointer"
                      style={{ borderColor: 'var(--border-subtle)' }}
                      onClick={() => setExpandedScanId(expanded ? '' : scan.id)}
                    >
                      <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {expanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                      </td>
                      <td className="px-2 py-2.5">
                        <div className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                          {scan.assetPath}
                        </div>
                        <div className="font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                          {scan.sha256.slice(0, 16)}…
                        </div>
                      </td>
                      <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                        {scan.scanner}
                      </td>
                      <td className="px-4 py-2.5">
                        <span className="inline-flex items-center gap-1.5 uppercase" style={{ color: 'var(--text-secondary)' }}>
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: SCAN_STATUS_DOT[scan.status] }}
                          />
                          {scan.status}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        {totalVulns === 0 ? (
                          <span className="inline-flex items-center rounded border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
                            {t('sec.scanClean')}
                          </span>
                        ) : (
                          <div className="flex flex-wrap items-center gap-1 font-mono text-[11px]">
                            {scan.criticalCount > 0 && (
                              <span className={`rounded border px-1.5 py-0.5 font-medium ${SEVERITY_BADGE.critical}`}>
                                C:{scan.criticalCount}
                              </span>
                            )}
                            {scan.highCount > 0 && (
                              <span className={`rounded border px-1.5 py-0.5 font-medium ${SEVERITY_BADGE.high}`}>
                                H:{scan.highCount}
                              </span>
                            )}
                            {scan.mediumCount > 0 && (
                              <span className={`rounded border px-1.5 py-0.5 font-medium ${SEVERITY_BADGE.medium}`}>
                                M:{scan.mediumCount}
                              </span>
                            )}
                            {scan.lowCount > 0 && (
                              <span className={`rounded border px-1.5 py-0.5 font-medium ${SEVERITY_BADGE.low}`}>
                                L:{scan.lowCount}
                              </span>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="tabular-nums px-6 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(scan.scannedAt ?? scan.createdAt)}
                      </td>
                    </tr>
                    {expanded && (
                      <tr style={{ backgroundColor: 'var(--bg-subtle)' }}>
                        <td colSpan={6} className="px-6 py-3">
                          {scan.errorMessage && (
                            <div className="mb-2 rounded border border-rose-500/30 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-600 dark:text-rose-400">
                              {scan.errorMessage}
                            </div>
                          )}
                          {findings.length === 0 ? (
                            <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
                              {t('sec.findingsEmpty')}
                            </div>
                          ) : (
                            <div
                              className="overflow-hidden rounded-md border"
                              style={{ backgroundColor: 'var(--bg-app)', borderColor: 'var(--border-subtle)' }}
                            >
                              <table className="w-full text-left text-xs">
                                <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                                  {findings.map((f, idx) => (
                                    <tr key={`${f.id}-${idx}`} style={{ borderColor: 'var(--border-subtle)' }}>
                                      <td className="px-3 py-2 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                                        {f.url ? (
                                          <a
                                            href={f.url}
                                            target="_blank"
                                            rel="noreferrer"
                                            className="inline-flex items-center gap-1 hover:underline"
                                          >
                                            {f.id}
                                            <ExternalLink className="h-3 w-3" />
                                          </a>
                                        ) : (
                                          f.id
                                        )}
                                      </td>
                                      <td className="px-3 py-2">
                                        <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${SEVERITY_BADGE[f.severity]}`}>
                                          {f.severity}
                                        </span>
                                      </td>
                                      <td className="px-3 py-2 font-mono" style={{ color: 'var(--text-secondary)' }}>
                                        {f.package || '—'}
                                        {f.installedVersion && ` ${f.installedVersion}`}
                                        {f.fixedVersion && ` → ${f.fixedVersion}`}
                                      </td>
                                      <td className="px-3 py-2" style={{ color: 'var(--text-muted)' }}>
                                        {f.title || '—'}
                                      </td>
                                      {canAdmin && (
                                        <td className="px-3 py-2 text-right">
                                          <Button
                                            size="sm"
                                            variant="secondary"
                                            onClick={() => {
                                              setAllowCve(f.id);
                                              setAllowPath(scan.assetPath);
                                            }}
                                          >
                                            {t('sec.exemptCve')}
                                          </Button>
                                        </td>
                                      )}
                                    </tr>
                                  ))}
                                </tbody>
                              </table>
                            </div>
                          )}
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })
            )}
          </tbody>
        </table>
      </section>

      {/* 3. Break-Glass Quarantine Allowlists (admin only) */}
      {canAdmin && (
        <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="border-b px-6 py-2 text-xs font-medium"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('sec.allowlistTitle')} ({allowlistsQuery.data?.total ?? 0})
          </div>

          <form
            onSubmit={handleCreateAllow}
            className="space-y-3 border-b px-6 py-4"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('sec.allowlistHint')}
            </p>
            <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
              <TextInput
                label={t('sec.allowCve')}
                value={allowCve}
                onChange={setAllowCve}
                placeholder="CVE-2026-0001"
                className="md:col-span-2"
              />
              <TextInput
                label={t('sec.allowPath')}
                value={allowPath}
                onChange={setAllowPath}
                placeholder="releases/app.tar.gz"
                className="md:col-span-3"
              />
              <TextInput
                label={t('sec.allowSha')}
                value={allowSha}
                onChange={setAllowSha}
                placeholder="64-hex sha256"
                className="md:col-span-2"
              />
              <TextInput
                label={t('sec.allowReason')}
                value={allowReason}
                onChange={setAllowReason}
                required
                placeholder={t('sec.allowReasonPlaceholder')}
                className="md:col-span-3"
              />
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={createAllowMut.isPending || (!allowCve.trim() && !allowPath.trim() && !allowSha.trim())}
                  className="w-full"
                >
                  <ShieldAlert className="h-3.5 w-3.5" />
                  {t('sec.allowAddBtn')}
                </Button>
              </div>
            </div>
            {createAllowMut.isError && (
              <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                {createAllowMut.error.message}
              </div>
            )}
          </form>

          <table className="w-full text-left text-xs">
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {(allowlistsQuery.data?.items ?? []).length === 0 ? (
                <tr>
                  <td className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                    {t('sec.allowEmpty')}
                  </td>
                </tr>
              ) : (
                (allowlistsQuery.data?.items ?? []).map((item) => (
                  <tr key={item.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5 font-mono">
                      <div className="flex flex-wrap gap-1.5">
                        {item.cveId && (
                          <code
                            className="rounded border px-1.5 py-0.5 text-[11px]"
                            style={{
                              backgroundColor: 'var(--bg-subtle)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-primary)',
                            }}
                          >
                            {item.cveId}
                          </code>
                        )}
                        {item.assetPath && (
                          <code
                            className="rounded border px-1.5 py-0.5 text-[11px]"
                            style={{
                              backgroundColor: 'var(--bg-subtle)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-secondary)',
                            }}
                          >
                            {item.assetPath}
                          </code>
                        )}
                        {item.sha256 && (
                          <code
                            className="rounded border px-1.5 py-0.5 text-[11px]"
                            style={{
                              backgroundColor: 'var(--bg-subtle)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-muted)',
                            }}
                          >
                            {item.sha256.slice(0, 16)}…
                          </code>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                      {item.reason}
                    </td>
                    <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {item.createdBy}
                    </td>
                    <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(item.createdAt)}
                    </td>
                    <td className="px-6 py-2.5 text-right">
                      <button
                        type="button"
                        disabled={deleteAllowMut.isPending}
                        onClick={() => deleteAllowMut.mutate(item.id)}
                        className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </section>
      )}

      {/* 4. SBOMs (SPDX / CycloneDX) */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('sec.sbomTitle')} ({sbomsQuery.data?.total ?? 0})
        </div>

        {canAdmin && (
          <form
            onSubmit={handleAttachSbom}
            className="space-y-3 border-b px-6 py-4"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
              <TextInput
                label={t('sec.triggerPath')}
                value={sbomPath}
                onChange={setSbomPath}
                required
                placeholder={firstAssetPath || t('sec.triggerPathPlaceholder')}
                leftIcon={<FileCode2 className="h-3.5 w-3.5" />}
                className="md:col-span-7"
              />
              <AppSelect
                label={t('sec.sbomFormat')}
                value={sbomFormat}
                onValueChange={(v) => {
                  if (v === 'spdx' || v === 'cyclonedx') setSbomFormat(v);
                }}
                options={[
                  { value: 'spdx', label: 'SPDX JSON' },
                  { value: 'cyclonedx', label: 'CycloneDX JSON' },
                ]}
                className="md:col-span-3"
              />
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={!sbomPath.trim() || !sbomJson.trim() || upsertSbomMut.isPending}
                  className="w-full"
                >
                  {t('sec.sbomAttachBtn')}
                </Button>
              </div>
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('sec.sbomDoc')}
              </label>
              <textarea
                value={sbomJson}
                onChange={(e) => setSbomJson(e.target.value)}
                rows={3}
                placeholder='{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","name":"app","packages":[...]}'
                className="w-full rounded-md border px-3 py-2 font-mono text-xs outline-none transition-colors focus:border-[var(--accent)]"
                style={{
                  backgroundColor: 'var(--bg-app)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              />
            </div>
            {(sbomParseErr || upsertSbomMut.isError) && (
              <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                {sbomParseErr || upsertSbomMut.error?.message}
              </div>
            )}
          </form>
        )}

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(sbomsQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.sbomEmpty')}
                </td>
              </tr>
            ) : (
              (sbomsQuery.data?.items ?? []).map((sbom) => (
                <tr key={sbom.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                  <td className="px-6 py-2.5 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                    {sbom.assetPath}
                  </td>
                  <td className="px-4 py-2.5">
                    <span
                      className="rounded border px-1.5 py-0.5 font-mono text-[11px] uppercase"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                        color: 'var(--text-secondary)',
                      }}
                    >
                      {sbom.format} {sbom.specVersion}
                    </span>
                  </td>
                  <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                    {t('sec.sbomComponents', { count: sbom.componentCount })}
                  </td>
                  <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(sbom.updatedAt)}
                  </td>
                  {canAdmin && (
                    <td className="px-6 py-2.5 text-right">
                      <button
                        type="button"
                        disabled={deleteSbomMut.isPending}
                        onClick={() => deleteSbomMut.mutate(sbom.id)}
                        className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </section>

      {/* 5. Signatures & Provenance */}
      <section>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('sec.sigTitle')} ({sigsQuery.data?.total ?? 0})
        </div>

        {canAdmin && (
          <form
            onSubmit={handleAttachSig}
            className="space-y-3 border-b px-6 py-4"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
              <TextInput
                label={t('sec.triggerPath')}
                value={sigPath}
                onChange={setSigPath}
                required
                placeholder={firstAssetPath || t('sec.triggerPathPlaceholder')}
                className="md:col-span-5"
              />
              <AppSelect
                label={t('sec.sigScheme')}
                value={sigScheme}
                onValueChange={(v) => {
                  if (v === 'cosign' || v === 'sigstore' || v === 'pgp') setSigScheme(v);
                }}
                options={[
                  { value: 'cosign', label: 'Cosign' },
                  { value: 'sigstore', label: 'Sigstore / DSSE' },
                  { value: 'pgp', label: 'OpenPGP' },
                ]}
                className="md:col-span-2"
              />
              <TextInput
                label={t('sec.sigKeyId')}
                value={sigKeyId}
                onChange={setSigKeyId}
                placeholder="optional keyId"
                className="md:col-span-3"
              />
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={!sigPath.trim() || attachSigMut.isPending}
                  className="w-full"
                >
                  {t('sec.sigAttachBtn')}
                </Button>
              </div>
            </div>
            <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
              <div>
                <label className="mb-1 block text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {t('sec.sigValue')}
                </label>
                <textarea
                  value={sigValue}
                  onChange={(e) => setSigValue(e.target.value)}
                  rows={2}
                  placeholder="Base64 signature or -----BEGIN PGP SIGNATURE-----"
                  className="w-full rounded-md border px-3 py-2 font-mono text-xs outline-none transition-colors focus:border-[var(--accent)]"
                  style={{
                    backgroundColor: 'var(--bg-app)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
              <div>
                <label className="mb-1 block text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {t('sec.sigPayload')}
                </label>
                <textarea
                  value={sigPayloadJson}
                  onChange={(e) => setSigPayloadJson(e.target.value)}
                  rows={2}
                  placeholder='{"critical":{"image":{"docker-manifest-digest":"sha256:..."},"type":"cosign container image signature"}}'
                  className="w-full rounded-md border px-3 py-2 font-mono text-xs outline-none transition-colors focus:border-[var(--accent)]"
                  style={{
                    backgroundColor: 'var(--bg-app)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
            </div>
            <TextInput
              label={t('sec.sigPubKey')}
              value={sigPubKey}
              onChange={setSigPubKey}
              placeholder="-----BEGIN PUBLIC KEY----- ..."
            />
            {(sigParseErr || attachSigMut.isError) && (
              <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                {sigParseErr || attachSigMut.error?.message}
              </div>
            )}
          </form>
        )}

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(sigsQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.sigEmpty')}
                </td>
              </tr>
            ) : (
              (sigsQuery.data?.items ?? []).map((sig) => (
                <tr key={sig.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                  <td className="px-6 py-2.5 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                    {sig.assetPath}
                  </td>
                  <td className="px-4 py-2.5 font-mono uppercase" style={{ color: 'var(--text-secondary)' }}>
                    {sig.scheme}
                  </td>
                  <td className="px-4 py-2.5">
                    <span
                      className={`inline-flex items-center gap-1.5 font-medium ${
                        sig.verified
                          ? 'text-emerald-600 dark:text-emerald-400'
                          : 'text-rose-600 dark:text-rose-400'
                      }`}
                    >
                      <span
                        className="h-1.5 w-1.5 rounded-full"
                        style={{ backgroundColor: sig.verified ? '#10b981' : '#f43f5e' }}
                      />
                      {sig.verified ? t('sec.sigVerified') : t('sec.sigFailed')}
                    </span>
                    {sig.verifyError && (
                      <div className="mt-0.5 text-[11px] text-rose-600 dark:text-rose-400">
                        {sig.verifyError}
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {sig.keyId || '—'}
                  </td>
                  <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(sig.verifiedAt ?? sig.createdAt)}
                  </td>
                  {canAdmin && (
                    <td className="px-6 py-2.5 text-right">
                      <button
                        type="button"
                        disabled={deleteSigMut.isPending}
                        onClick={() => deleteSigMut.mutate(sig.id)}
                        className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </section>
    </div>
  );
}
