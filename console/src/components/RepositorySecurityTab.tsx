import { Fragment, useEffect, useMemo, useState, type FormEvent } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  Plus,
  ScanSearch,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  X,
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
  listSigningKeys,
  triggerRepositoryScan,
  upsertAssetSbom,
  upsertRepositorySecurityPolicy,
} from '../client/sdk.gen';
import type { Asset, VulnerabilityFinding, VulnerabilityScan } from '../client/types.gen';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { CopyButton } from './ui/CopyButton';
import { FileDropzone } from './ui/FileDropzone';
import { TextInput } from './ui/Input';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';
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
  const toast = useToast();
  const qc = useQueryClient();
  const isGroup = repoType === 'group';
  const canEditPolicy = canAdmin && !isGroup;

  // Dialog open states
  const [scanDialogOpen, setScanDialogOpen] = useState(false);
  const [allowDialogOpen, setAllowDialogOpen] = useState(false);
  const [sbomDialogOpen, setSbomDialogOpen] = useState(false);
  const [sigDialogOpen, setSigDialogOpen] = useState(false);
  const [pendingDeleteAllow, setPendingDeleteAllow] = useState<{ id: string; label: string } | null>(null);
  const [pendingDeleteSbom, setPendingDeleteSbom] = useState<{ id: string; label: string } | null>(null);
  const [pendingDeleteSig, setPendingDeleteSig] = useState<{ id: string; label: string } | null>(null);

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
  const [sbomFormat, setSbomFormat] = useState<'spdx' | 'cyclonedx'>('cyclonedx');
  const [sbomJson, setSbomJson] = useState('');
  const [sbomFile, setSbomFile] = useState<File | null>(null);
  const [sbomParseErr, setSbomParseErr] = useState('');

  // Signature form state
  const [sigPath, setSigPath] = useState('');
  const [sigScheme, setSigScheme] = useState<'cosign' | 'sigstore' | 'pgp'>('cosign');
  const [sigKeyId, setSigKeyId] = useState('__none__');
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

  const signaturesQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'signatures'],
    enabled: Boolean(repoId),
    queryFn: async () => unwrap(await listAssetSignatures({ path: { id: repoId } })),
  });

  const signingKeysQuery = useQuery({
    queryKey: ['security', 'signing-keys'],
    enabled: canAdmin,
    queryFn: async () => unwrap(await listSigningKeys()),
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

  const assetOptions = useMemo(
    () =>
      assets.map((a) => ({
        value: a.path,
        label: a.path.split('/').pop() ?? a.path,
        description: a.path,
      })),
    [assets],
  );

  const assetByPath = useMemo(() => new Map(assets.map((a) => [a.path, a])), [assets]);

  const detectedCves = useMemo(() => {
    const set = new Set<string>();
    for (const s of scansQuery.data?.items ?? []) {
      for (const f of s.findings ?? []) {
        if (f.id) set.add(f.id);
      }
    }
    return Array.from(set).slice(0, 12);
  }, [scansQuery.data]);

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
      toast.success(t('sec.policySaved'));
      setTimeout(() => setPolicySaved(false), 2400);
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'policy'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const triggerScanMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await triggerRepositoryScan({
          path: { id: repoId },
          body: { assetPath: scanPath.trim(), scanner: scanDriver },
        }),
      ),
    onSuccess: () => {
      setScanPath('');
      setScanDialogOpen(false);
      toast.success(t('toast.triggered'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'scans'] });
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const createAllowMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createQuarantineAllowlist({
          path: { id: repoId },
          body: {
            cveId: allowCve.trim() || undefined,
            assetPath: allowPath.trim() || undefined,
            sha256: allowSha.trim() || undefined,
            reason: allowReason.trim(),
          },
        }),
      ),
    onSuccess: () => {
      setAllowCve('');
      setAllowPath('');
      setAllowSha('');
      setAllowReason('');
      setAllowDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'allowlists'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteAllowMut = useMutation({
    mutationFn: async (allowlistId: string) =>
      unwrapVoid(await deleteQuarantineAllowlist({ path: { id: repoId, allowlistId } })),
    onSuccess: () => {
      setPendingDeleteAllow(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'allowlists'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const upsertSbomMut = useMutation({
    mutationFn: async (doc: unknown) =>
      unwrap(
        await upsertAssetSbom({
          path: { id: repoId },
          body: { assetPath: sbomPath.trim(), format: sbomFormat, document: doc },
        }),
      ),
    onSuccess: () => {
      setSbomPath('');
      setSbomJson('');
      setSbomFile(null);
      setSbomParseErr('');
      setSbomDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'sboms'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteSbomMut = useMutation({
    mutationFn: async (sbomId: string) =>
      unwrapVoid(await deleteAssetSbom({ path: { id: repoId, sbomId } })),
    onSuccess: () => {
      setPendingDeleteSbom(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'sboms'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const attachSigMut = useMutation({
    mutationFn: async (payload?: unknown) =>
      unwrap(
        await attachAssetSignature({
          path: { id: repoId },
          body: {
            assetPath: sigPath.trim(),
            scheme: sigScheme,
            keyId: sigKeyId === '__none__' ? undefined : sigKeyId,
            publicKeyPem: sigPubKey.trim() || undefined,
            signature: sigValue.trim(),
            payload,
          },
        }),
      ),
    onSuccess: () => {
      setSigPath('');
      setSigKeyId('__none__');
      setSigPubKey('');
      setSigValue('');
      setSigPayloadJson('');
      setSigParseErr('');
      setSigDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'signatures'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteSigMut = useMutation({
    mutationFn: async (signatureId: string) =>
      unwrapVoid(await deleteAssetSignature({ path: { id: repoId, signatureId } })),
    onSuccess: () => {
      setPendingDeleteSig(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'signatures'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const handleSbomFileChange = async (file: File | null) => {
    setSbomFile(file);
    if (!file) return;
    const text = await file.text();
    setSbomJson(text);
    setSbomParseErr('');
  };

  const handleSbomSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!sbomPath.trim()) return;
    try {
      const parsed: unknown = JSON.parse(sbomJson);
      setSbomParseErr('');
      upsertSbomMut.mutate(parsed);
    } catch {
      setSbomParseErr('Invalid JSON');
    }
  };

  const handleSigSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!sigPath.trim() || !sigValue.trim()) return;
    let parsedPayload: unknown = undefined;
    if (sigPayloadJson.trim()) {
      try {
        parsedPayload = JSON.parse(sigPayloadJson);
        setSigParseErr('');
      } catch {
        setSigParseErr('Invalid JSON');
        return;
      }
    }
    attachSigMut.mutate(parsedPayload);
  };

  const scans = scansQuery.data?.items ?? [];
  const allowlists = allowlistsQuery.data?.items ?? [];
  const sboms = sbomsQuery.data?.items ?? [];
  const signatures = signaturesQuery.data?.items ?? [];
  const signingKeys = signingKeysQuery.data?.items ?? [];

  return (
    <Tabs.Root defaultValue="scans">
      <Tabs.List
        className="flex flex-wrap items-center gap-1 border-b px-6 py-2"
        style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
      >
        <SubTabTrigger value="scans">
          {t('sec.subTabPolicyScans')} ({scans.length})
        </SubTabTrigger>
        {canAdmin && (
          <SubTabTrigger value="allowlists">
            {t('sec.subTabAllowlists')} ({allowlists.length})
          </SubTabTrigger>
        )}
        <SubTabTrigger value="sboms">
          {t('sec.subTabSboms')} ({sboms.length})
        </SubTabTrigger>
        <SubTabTrigger value="signatures">
          {t('sec.subTabSignatures')} ({signatures.length})
        </SubTabTrigger>
      </Tabs.List>

      {/* Sub-tab 1: Policy & Scans */}
      <Tabs.Content value="scans" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
        <section className="space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <h2 className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                <ShieldCheck className="h-4 w-4" style={{ color: 'var(--accent)' }} />
                {t('sec.policyTitle')}
              </h2>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('sec.policyHint')}
              </p>
            </div>
            {canEditPolicy && (
              <div className="flex items-center gap-2">
                {policySaved && (
                  <span className="inline-flex items-center gap-1 text-xs text-emerald-600 dark:text-emerald-400">
                    <Check className="h-3.5 w-3.5" />
                    {t('sec.policySaved')}
                  </span>
                )}
                <Button
                  size="sm"
                  variant="primary"
                  disabled={savePolicyMut.isPending}
                  onClick={() => savePolicyMut.mutate()}
                >
                  {savePolicyMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
              </div>
            )}
          </div>

          {isGroup && (
            <div
              className="rounded-md border px-3 py-2 text-xs"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              {t('sec.groupPolicyNote')}
            </div>
          )}

          <div className="grid max-w-4xl grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <AppSelect
              label={t('sec.scannerDriver')}
              value={scannerDriver}
              disabled={!canEditPolicy}
              onValueChange={(v) => {
                if (v === 'builtin' || v === 'trivy' || v === 'grype') setScannerDriver(v);
              }}
              options={[
                { value: 'builtin', label: 'Builtin (SBOM / Advisory)' },
                { value: 'trivy', label: 'Trivy (CLI)' },
                { value: 'grype', label: 'Grype (CLI)' },
              ]}
            />
            <AppSelect
              label={t('sec.blockSeverity')}
              value={blockSeverity}
              disabled={!canEditPolicy}
              onValueChange={(v) => {
                if (v === 'critical' || v === 'high' || v === 'medium' || v === 'low') setBlockSeverity(v);
              }}
              options={[
                { value: 'critical', label: 'CRITICAL' },
                { value: 'high', label: 'HIGH+' },
                { value: 'medium', label: 'MEDIUM+' },
                { value: 'low', label: 'LOW+' },
              ]}
            />
          </div>

          <div className="grid max-w-4xl grid-cols-1 gap-2.5 sm:grid-cols-2">
            <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
              <AppSwitch checked={scanOnPublish} disabled={!canEditPolicy} onCheckedChange={setScanOnPublish} label={t('sec.scanOnPublish')} description={t('sec.scanOnPublishHint')} />
            </div>
            <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
              <AppSwitch checked={quarantineEnabled} disabled={!canEditPolicy} onCheckedChange={setQuarantineEnabled} label={t('sec.quarantineEnabled')} description={t('sec.quarantineEnabledHint')} />
            </div>
            <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
              <AppSwitch checked={blockUnscanned} disabled={!canEditPolicy} onCheckedChange={setBlockUnscanned} label={t('sec.blockUnscanned')} description={t('sec.blockUnscannedHint')} />
            </div>
            <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
              <AppSwitch checked={requireSignature} disabled={!canEditPolicy} onCheckedChange={setRequireSignature} label={t('sec.requireSignature')} description={t('sec.requireSignatureHint')} />
            </div>
          </div>

          {savePolicyMut.isError && (
            <div className="text-xs text-rose-600 dark:text-rose-400">{savePolicyMut.error.message}</div>
          )}
        </section>

        {/* Scans table */}
        <section style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="flex items-center justify-between border-b px-6 py-2.5"
            style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
          >
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('sec.scansTitle')} ({scans.length})
            </span>
            {canAdmin && (
              <Dialog.Root open={scanDialogOpen} onOpenChange={setScanDialogOpen}>
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary" disabled={assetOptions.length === 0}>
                    <ScanSearch className="h-3.5 w-3.5" />
                    {t('sec.triggerBtn')}
                  </Button>
                </Dialog.Trigger>
                <ModalFrame title={t('sec.triggerBtn')}>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      if (!scanPath.trim()) return;
                      triggerScanMut.mutate();
                    }}
                    className="space-y-3.5"
                  >
                    <AppSelect
                      label={t('sec.triggerPath')}
                      value={scanPath}
                      onValueChange={setScanPath}
                      placeholder={t('sec.selectAsset')}
                      options={assetOptions}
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
                    />
                    {triggerScanMut.isError && (
                      <div className="text-xs text-rose-600 dark:text-rose-400">{triggerScanMut.error.message}</div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={!scanPath || triggerScanMut.isPending}>
                        <ScanSearch className="h-3.5 w-3.5" />
                        {triggerScanMut.isPending ? t('sec.triggering') : t('sec.triggerBtn')}
                      </Button>
                    </div>
                  </form>
                </ModalFrame>
              </Dialog.Root>
            )}
          </div>

          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b text-[11px] font-medium uppercase tracking-wider" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                <tr>
                  <th className="w-8 px-4 py-2" />
                  <th className="px-4 py-2">{t('sec.colAsset')}</th>
                  <th className="px-4 py-2">{t('sec.colScanner')}</th>
                  <th className="px-4 py-2">{t('sec.colStatus')}</th>
                  <th className="px-4 py-2">{t('sec.colSummary')}</th>
                  <th className="px-6 py-2">{t('sec.colScanned')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {scans.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-6 py-10 text-center" style={{ color: 'var(--text-muted)' }}>
                      {t('sec.scansEmpty')}
                    </td>
                  </tr>
                ) : (
                  scans.map((scan) => {
                    const expanded = expandedScanId === scan.id;
                    const findings = scan.findings ?? [];
                    const totalFindings = scan.criticalCount + scan.highCount + scan.mediumCount + scan.lowCount + scan.unknownCount;
                    return (
                      <Fragment key={scan.id}>
                        <tr
                          onClick={() => setExpandedScanId(expanded ? '' : scan.id)}
                          className="lin-row cursor-pointer"
                          style={{ borderColor: 'var(--border-subtle)' }}
                        >
                          <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                            {expanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                          </td>
                          <td className="px-4 py-2.5">
                            <div className="flex items-center gap-1">
                              <span className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                                {scan.assetPath}
                              </span>
                              <CopyButton value={scan.assetPath} />
                            </div>
                            <div className="flex items-center gap-1 font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                              <span>{scan.sha256.slice(0, 16)}…</span>
                              <CopyButton value={scan.sha256} />
                            </div>
                          </td>
                          <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                            {scan.scanner}
                          </td>
                          <td className="px-4 py-2.5">
                            <span className="inline-flex items-center gap-1.5 font-mono text-[11px] uppercase" style={{ color: 'var(--text-secondary)' }}>
                              <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: SCAN_STATUS_DOT[scan.status] }} />
                              {scan.status}
                            </span>
                          </td>
                          <td className="px-4 py-2.5">
                            {scan.status === 'failed' ? (
                              <span className="text-rose-600 dark:text-rose-400">{scan.errorMessage || 'failed'}</span>
                            ) : totalFindings === 0 ? (
                              <span className="rounded border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 text-[11px] text-emerald-600 dark:text-emerald-400">
                                {t('sec.scanClean')}
                              </span>
                            ) : (
                              <div className="flex flex-wrap gap-1 font-mono text-[10px]">
                                {scan.criticalCount > 0 && <span className={`rounded border px-1.5 py-0.5 ${SEVERITY_BADGE.critical}`}>C:{scan.criticalCount}</span>}
                                {scan.highCount > 0 && <span className={`rounded border px-1.5 py-0.5 ${SEVERITY_BADGE.high}`}>H:{scan.highCount}</span>}
                                {scan.mediumCount > 0 && <span className={`rounded border px-1.5 py-0.5 ${SEVERITY_BADGE.medium}`}>M:{scan.mediumCount}</span>}
                                {scan.lowCount > 0 && <span className={`rounded border px-1.5 py-0.5 ${SEVERITY_BADGE.low}`}>L:{scan.lowCount}</span>}
                              </div>
                            )}
                          </td>
                          <td className="tabular-nums px-6 py-2.5" style={{ color: 'var(--text-muted)' }}>
                            {formatDate(scan.scannedAt ?? scan.createdAt)}
                          </td>
                        </tr>
                        {expanded && (
                          <tr style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
                            <td colSpan={6} className="px-6 py-3">
                              {findings.length === 0 ? (
                                <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
                                  {scan.errorMessage || t('sec.findingsEmpty')}
                                </div>
                              ) : (
                                <div className="space-y-1.5">
                                  {findings.map((f, idx) => (
                                    <div
                                      key={`${f.id}-${f.package ?? ''}-${idx}`}
                                      className="flex flex-wrap items-center justify-between gap-2 rounded border px-3 py-2 text-xs"
                                      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
                                    >
                                      <div className="flex flex-wrap items-center gap-2">
                                        <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${SEVERITY_BADGE[f.severity]}`}>
                                          {f.severity}
                                        </span>
                                        <span className="font-mono font-semibold" style={{ color: 'var(--text-primary)' }}>
                                          {f.id}
                                        </span>
                                        <CopyButton value={f.id} />
                                        {f.package && (
                                          <span className="font-mono" style={{ color: 'var(--text-secondary)' }}>
                                            {f.package}{f.installedVersion ? `@${f.installedVersion}` : ''}
                                          </span>
                                        )}
                                        {f.fixedVersion && (
                                          <span className="text-emerald-600 dark:text-emerald-400">→ {f.fixedVersion}</span>
                                        )}
                                      </div>
                                      <div className="flex items-center gap-2" style={{ color: 'var(--text-muted)' }}>
                                        {f.title && <span className="max-w-md truncate">{f.title}</span>}
                                        {f.url && (
                                          <a href={f.url} target="_blank" rel="noreferrer" className="inline-flex items-center hover:underline" style={{ color: 'var(--accent-text)' }}>
                                            <ExternalLink className="h-3 w-3" />
                                          </a>
                                        )}
                                      </div>
                                    </div>
                                  ))}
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
          </div>
        </section>
      </Tabs.Content>

      {/* Sub-tab 2: Break-Glass Allowlists */}
      {canAdmin && (
        <Tabs.Content value="allowlists">
          <div
            className="flex items-center justify-between border-b px-6 py-2.5"
            style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
          >
            <div>
              <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('sec.allowlistTitle')} ({allowlists.length})
              </span>
              <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('sec.allowlistHint')}</p>
            </div>
            <Dialog.Root open={allowDialogOpen} onOpenChange={setAllowDialogOpen}>
              <Dialog.Trigger asChild>
                <Button size="sm" variant="primary">
                  <Plus className="h-3.5 w-3.5" />
                  {t('sec.allowAddBtn')}
                </Button>
              </Dialog.Trigger>
              <ModalFrame title={t('sec.allowAddBtn')}>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (!allowReason.trim()) return;
                    createAllowMut.mutate();
                  }}
                  className="space-y-3.5"
                >
                  <AppSelect
                    label={t('sec.allowPath')}
                    value={allowPath}
                    onValueChange={(val) => {
                      setAllowPath(val);
                      const matched = assetByPath.get(val);
                      if (matched) setAllowSha(matched.sha256);
                    }}
                    placeholder={t('sec.selectAsset')}
                    options={assetOptions}
                  />
                  <TextInput label={t('sec.allowCve')} value={allowCve} onChange={setAllowCve} placeholder="CVE-2026-0001" />
                  {detectedCves.length > 0 && (
                    <div className="flex flex-wrap gap-1">
                      {detectedCves.map((cve) => (
                        <button
                          key={cve}
                          type="button"
                          onClick={() => setAllowCve(cve)}
                          className="cursor-pointer rounded border px-1.5 py-0.5 font-mono text-[10px] hover:bg-[var(--bg-hover)]"
                          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
                        >
                          {cve}
                        </button>
                      ))}
                    </div>
                  )}
                  <TextInput label={t('sec.allowSha')} value={allowSha} onChange={setAllowSha} placeholder="auto-filled from asset" />
                  <TextInput label={t('sec.allowReason')} value={allowReason} onChange={setAllowReason} required placeholder={t('sec.allowReasonPlaceholder')} />
                  {createAllowMut.isError && (
                    <div className="text-xs text-rose-600 dark:text-rose-400">{createAllowMut.error.message}</div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                    </Dialog.Close>
                    <Button type="submit" variant="primary" disabled={!allowReason.trim() || createAllowMut.isPending}>
                      <ShieldAlert className="h-3.5 w-3.5" />
                      {t('sec.allowAddBtn')}
                    </Button>
                  </div>
                </form>
              </ModalFrame>
            </Dialog.Root>
          </div>

          <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {allowlists.length === 0 ? (
              <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('sec.allowEmpty')}
              </div>
            ) : (
              allowlists.map((al) => (
                <div key={al.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="flex flex-wrap items-center gap-2">
                    {al.cveId && (
                      <span className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono font-medium" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-primary)' }}>
                        {al.cveId}
                        <CopyButton value={al.cveId} />
                      </span>
                    )}
                    {al.assetPath && (
                      <span className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}>
                        {al.assetPath}
                        <CopyButton value={al.assetPath} />
                      </span>
                    )}
                    {al.sha256 && (
                      <span className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                        {al.sha256.slice(0, 16)}…
                        <CopyButton value={al.sha256} />
                      </span>
                    )}
                    <span style={{ color: 'var(--text-secondary)' }}>{al.reason}</span>
                  </div>
                  <div className="flex items-center gap-3 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    <span>{al.createdBy}</span>
                    <span className="tabular-nums">{formatDate(al.createdAt)}</span>
                    <button
                      type="button"
                      onClick={() =>
                        setPendingDeleteAllow({
                          id: al.id,
                          label: al.cveId || al.assetPath || al.reason,
                        })
                      }
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </Tabs.Content>
      )}

      {/* Sub-tab 3: SBOMs */}
      <Tabs.Content value="sboms">
        <div
          className="flex items-center justify-between border-b px-6 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('sec.sbomTitle')} ({sboms.length})
          </span>
          {canAdmin && (
            <Dialog.Root open={sbomDialogOpen} onOpenChange={setSbomDialogOpen}>
              <Dialog.Trigger asChild>
                <Button size="sm" variant="primary" disabled={assetOptions.length === 0}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('sec.sbomAttachBtn')}
                </Button>
              </Dialog.Trigger>
              <ModalFrame title={t('sec.sbomAttachBtn')}>
                <form onSubmit={handleSbomSubmit} className="space-y-3.5">
                  <AppSelect
                    label={t('sec.triggerPath')}
                    value={sbomPath}
                    onValueChange={setSbomPath}
                    placeholder={t('sec.selectAsset')}
                    options={assetOptions}
                  />
                  <AppSelect
                    label={t('sec.sbomFormat')}
                    value={sbomFormat}
                    onValueChange={(v) => {
                      if (v === 'spdx' || v === 'cyclonedx') setSbomFormat(v);
                    }}
                    options={[
                      { value: 'cyclonedx', label: 'CycloneDX JSON' },
                      { value: 'spdx', label: 'SPDX JSON' },
                    ]}
                  />
                  <FileDropzone
                    file={sbomFile}
                    onFileChange={(f) => void handleSbomFileChange(f)}
                    placeholder={t('sec.sbomDropzone')}
                  />
                  <div>
                    <label className="mb-1 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                      {t('sec.sbomDoc')}
                    </label>
                    <textarea
                      value={sbomJson}
                      onChange={(e) => setSbomJson(e.target.value)}
                      rows={5}
                      placeholder='{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}'
                      className="w-full rounded-md border px-2.5 py-2 font-mono text-xs outline-none focus:border-[var(--accent)]"
                      style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                  {(sbomParseErr || upsertSbomMut.isError) && (
                    <div className="text-xs text-rose-600 dark:text-rose-400">
                      {sbomParseErr || upsertSbomMut.error?.message}
                    </div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                    </Dialog.Close>
                    <Button type="submit" variant="primary" disabled={!sbomPath || !sbomJson.trim() || upsertSbomMut.isPending}>
                      <FileCode2 className="h-3.5 w-3.5" />
                      {t('sec.sbomAttachBtn')}
                    </Button>
                  </div>
                </form>
              </ModalFrame>
            </Dialog.Root>
          )}
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {sboms.length === 0 ? (
            <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('sec.sbomEmpty')}
            </div>
          ) : (
            sboms.map((sb) => (
              <div key={sb.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex items-center gap-1.5">
                  <span className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>{sb.assetPath}</span>
                  <CopyButton value={sb.assetPath} />
                </div>
                <div className="flex items-center gap-3">
                  <span className="rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                    {sb.format}{sb.specVersion ? ` ${sb.specVersion}` : ''}
                  </span>
                  <span className="tabular-nums" style={{ color: 'var(--text-muted)' }}>
                    {t('sec.sbomComponents', { count: sb.componentCount })}
                  </span>
                  <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(sb.updatedAt)}
                  </span>
                  {canAdmin && (
                    <button
                      type="button"
                      onClick={() => setPendingDeleteSbom({ id: sb.id, label: sb.assetPath })}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))
          )}
        </div>
      </Tabs.Content>

      {/* Sub-tab 4: Signatures */}
      <Tabs.Content value="signatures">
        <div
          className="flex items-center justify-between border-b px-6 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('sec.sigTitle')} ({signatures.length})
          </span>
          {canAdmin && (
            <Dialog.Root open={sigDialogOpen} onOpenChange={setSigDialogOpen}>
              <Dialog.Trigger asChild>
                <Button size="sm" variant="primary" disabled={assetOptions.length === 0}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('sec.sigAttachBtn')}
                </Button>
              </Dialog.Trigger>
              <ModalFrame title={t('sec.sigAttachBtn')}>
                <form onSubmit={handleSigSubmit} className="space-y-3.5">
                  <AppSelect
                    label={t('sec.triggerPath')}
                    value={sigPath}
                    onValueChange={setSigPath}
                    placeholder={t('sec.selectAsset')}
                    options={assetOptions}
                  />
                  <div className="grid grid-cols-2 gap-3">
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
                    />
                    <AppSelect
                      label={t('sec.sigKeyId')}
                      value={sigKeyId}
                      onValueChange={setSigKeyId}
                      options={[
                        { value: '__none__', label: t('sec.sigKeyAuto') },
                        ...signingKeys.map((k) => ({
                          value: k.id,
                          label: k.name,
                          description: k.fingerprint.slice(-16),
                        })),
                      ]}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                      {t('sec.sigValue')}
                    </label>
                    <textarea
                      value={sigValue}
                      onChange={(e) => setSigValue(e.target.value)}
                      rows={3}
                      placeholder="Base64 signature or -----BEGIN PGP SIGNATURE-----"
                      className="w-full rounded-md border px-2.5 py-1.5 font-mono text-xs outline-none focus:border-[var(--accent)]"
                      style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                      {t('sec.sigPayload')}
                    </label>
                    <textarea
                      value={sigPayloadJson}
                      onChange={(e) => setSigPayloadJson(e.target.value)}
                      rows={3}
                      placeholder='{"critical":{"image":{"docker-manifest-digest":"sha256:..."},"type":"cosign container image signature"}}'
                      className="w-full rounded-md border px-2.5 py-1.5 font-mono text-xs outline-none focus:border-[var(--accent)]"
                      style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)', color: 'var(--text-primary)' }}
                    />
                  </div>
                  <TextInput label={t('sec.sigPubKey')} value={sigPubKey} onChange={setSigPubKey} placeholder="-----BEGIN PUBLIC KEY-----" />
                  {(sigParseErr || attachSigMut.isError) && (
                    <div className="text-xs text-rose-600 dark:text-rose-400">
                      {sigParseErr || attachSigMut.error?.message}
                    </div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                    </Dialog.Close>
                    <Button type="submit" variant="primary" disabled={!sigPath || !sigValue.trim() || attachSigMut.isPending}>
                      <ShieldCheck className="h-3.5 w-3.5" />
                      {t('sec.sigAttachBtn')}
                    </Button>
                  </div>
                </form>
              </ModalFrame>
            </Dialog.Root>
          )}
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {signatures.length === 0 ? (
            <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('sec.sigEmpty')}
            </div>
          ) : (
            signatures.map((sig) => (
              <div key={sig.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>{sig.assetPath}</span>
                  <CopyButton value={sig.assetPath} />
                  <span className="rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                    {sig.scheme}
                  </span>
                  <span className={`inline-flex items-center gap-1 font-medium ${sig.verified ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'}`}>
                    <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: sig.verified ? '#10b981' : '#f43f5e' }} />
                    {sig.verified ? t('sec.sigVerified') : t('sec.sigFailed')}
                  </span>
                  {sig.verifyError && (
                    <span className="text-[11px] text-rose-500">{sig.verifyError}</span>
                  )}
                </div>
                <div className="flex items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <span className="font-mono">{sig.sha256.slice(0, 16)}…</span>
                  <CopyButton value={sig.sha256} />
                  <span className="tabular-nums">{formatDate(sig.createdAt)}</span>
                  {canAdmin && (
                    <button
                      type="button"
                      onClick={() => setPendingDeleteSig({ id: sig.id, label: `${sig.assetPath} (${sig.scheme})` })}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))
          )}
        </div>
      </Tabs.Content>

      <ConfirmDialog
        open={Boolean(pendingDeleteAllow)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteAllow(null);
        }}
        title={t('confirm.deleteAllowlistTitle')}
        description={t('confirm.deleteAllowlistDesc')}
        targetName={pendingDeleteAllow?.label}
        confirmLabel={t('common.delete')}
        loading={deleteAllowMut.isPending}
        onConfirm={() => {
          if (pendingDeleteAllow) deleteAllowMut.mutate(pendingDeleteAllow.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteSbom)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteSbom(null);
        }}
        title={t('confirm.deleteSbomTitle')}
        description={t('confirm.deleteSbomDesc')}
        targetName={pendingDeleteSbom?.label}
        confirmLabel={t('common.delete')}
        loading={deleteSbomMut.isPending}
        onConfirm={() => {
          if (pendingDeleteSbom) deleteSbomMut.mutate(pendingDeleteSbom.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteSig)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteSig(null);
        }}
        title={t('confirm.deleteSigTitle')}
        description={t('confirm.deleteSigDesc')}
        targetName={pendingDeleteSig?.label}
        confirmLabel={t('common.delete')}
        loading={deleteSigMut.isPending}
        onConfirm={() => {
          if (pendingDeleteSig) deleteSigMut.mutate(pendingDeleteSig.id);
        }}
      />
    </Tabs.Root>
  );
}

function SubTabTrigger({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer rounded-md px-2.5 py-1.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] data-[state=active]:bg-[var(--bg-active)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}

function ModalFrame({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
      <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-lg -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
        <div className="mb-4 flex items-center justify-between">
          <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
            {title}
          </Dialog.Title>
          <Dialog.Close className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]" style={{ color: 'var(--text-muted)' }}>
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>
        {children}
      </Dialog.Content>
    </Dialog.Portal>
  );
}
