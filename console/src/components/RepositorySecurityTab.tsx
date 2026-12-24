import { Fragment, useEffect, useMemo, useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  Plus,
  Repeat2,
  ScanSearch,
  Server,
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
import { AppSubTabTrigger } from './ui/AppTabs';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { CopyButton } from './ui/CopyButton';
import { EmptyState } from './ui/EmptyState';
import { FileDropzone } from './ui/FileDropzone';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { StatusBadge, type StatusTone } from './ui/StatusBadge';
import { AppSwitch } from './ui/Switch';
import { LicensePolicySection } from './licenses/LicensePolicySection';
import { Textarea } from './ui/Textarea';
import { useToast } from './ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildUpsertSecurityPolicyBody,
  MAX_IGNORED_VULN_IDS,
  normalizeIgnoredVulnerabilityIds,
  normalizeVulnerabilityId,
  resolveScannerModeOption,
  validateVulnerabilityId,
  type ScannerModeOption,
} from '../lib/m4Payloads';

interface RepositorySecurityTabProps {
  repoId: string;
  repoType: 'hosted' | 'proxy' | 'group';
  canAdmin: boolean;
  canManageWaivers?: boolean;
  canAttachEvidence?: boolean;
  canReadScans?: boolean;
  assets: Asset[];
}

const SEVERITY_TONE: Record<VulnerabilityFinding['severity'], StatusTone> = {
  critical: 'danger',
  high: 'warning',
  medium: 'info',
  low: 'neutral',
  unknown: 'neutral',
};

const SCAN_STATUS_TONE: Record<VulnerabilityScan['status'], StatusTone> = {
  pending: 'info',
  running: 'warning',
  completed: 'success',
  failed: 'danger',
};

export function RepositorySecurityTab({
  repoId,
  repoType,
  canAdmin,
  canManageWaivers = canAdmin,
  canAttachEvidence = canAdmin,
  canReadScans = true,
  assets,
}: RepositorySecurityTabProps) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const isGroup = repoType === 'group';
  const canEditPolicy = canAdmin;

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
  const [groupScanReuse, setGroupScanReuse] = useState(false);
  const [quarantineEnabled, setQuarantineEnabled] = useState(false);
  const [blockSeverity, setBlockSeverity] = useState<'critical' | 'high' | 'medium' | 'low'>('critical');
  const [blockUnscanned, setBlockUnscanned] = useState(false);
  const [requireSignature, setRequireSignature] = useState(false);
  const [scannerMode, setScannerMode] = useState<ScannerModeOption>('builtin');
  const [ignoredVulns, setIgnoredVulns] = useState<string[]>([]);
  const [ignoredVulnDraft, setIgnoredVulnDraft] = useState('');
  const [ignoredVulnError, setIgnoredVulnError] = useState('');
  const [policySaved, setPolicySaved] = useState(false);

  // Trigger scan state
  const [scanPath, setScanPath] = useState('');
  const [scanDriver, setScanDriver] = useState<'__policy__' | 'builtin' | 'trivy' | 'grype' | 'sidecar'>('__policy__');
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
    enabled: Boolean(repoId) && canReadScans,
    queryFn: async () => unwrap(await listRepositoryScans({ path: { id: repoId }, query: { limit: 100 } })),
  });

  const allowlistsQuery = useQuery({
    queryKey: ['repository', repoId, 'security', 'allowlists'],
    enabled: Boolean(repoId) && canManageWaivers,
    retry: false,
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

  const saved = policyQuery.data;
  const savedScannerMode = saved && resolveScannerModeOption(saved);
  useEffect(() => {
    if (!savedScannerMode) return;
    setScanOnPublish(Boolean(saved?.scanOnPublish));
    setGroupScanReuse(Boolean(saved?.groupScanReuse));
    setQuarantineEnabled(Boolean(saved?.quarantineEnabled));
    setBlockSeverity(saved?.blockSeverity ?? 'critical');
    setBlockUnscanned(Boolean(saved?.blockUnscanned));
    setRequireSignature(Boolean(saved?.requireSignature));
    setScannerMode(savedScannerMode);
    setIgnoredVulns(normalizeIgnoredVulnerabilityIds(saved?.ignoredVulnerabilityIds ?? []));
    setIgnoredVulnDraft('');
    setIgnoredVulnError('');
  }, [repoId, saved?.scanOnPublish, saved?.groupScanReuse, saved?.quarantineEnabled, saved?.blockSeverity,
    saved?.blockUnscanned, saved?.requireSignature, savedScannerMode, saved?.ignoredVulnerabilityIds]);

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
          body: buildUpsertSecurityPolicyBody({
            repoType,
            scannerMode,
            blockSeverity,
            scanOnPublish,
            groupScanReuse,
            quarantineEnabled,
            blockUnscanned,
            requireSignature,
            ignoredVulnerabilityIds: ignoredVulns,
          }),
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

  const handleAddIgnoredVuln = () => {
    const tokens = ignoredVulnDraft
      .split(/[\s,;]+/)
      .map((item) => item.trim())
      .filter(Boolean);
    if (tokens.length === 0) return;

    for (const tok of tokens) {
      const err = validateVulnerabilityId(tok);
      if (err === 'invalid_format') {
        setIgnoredVulnError(t('sec.ignoredVulnsInvalid'));
        return;
      }
    }

    const next = normalizeIgnoredVulnerabilityIds([
      ...ignoredVulns,
      ...tokens.map(normalizeVulnerabilityId),
    ]);
    if (next.length >= MAX_IGNORED_VULN_IDS && ignoredVulns.length >= MAX_IGNORED_VULN_IDS) {
      setIgnoredVulnError(t('sec.ignoredVulnsLimit'));
      return;
    }

    setIgnoredVulns(next);
    setIgnoredVulnDraft('');
    setIgnoredVulnError('');
  };

  const invalidateAssetEvidence = () => {
    void qc.invalidateQueries({ queryKey: ['repository', repoId, 'tree'] });
    void qc.invalidateQueries({ queryKey: ['repository', repoId, 'assets-paged-evidence'] });
  };

  const triggerScanMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await triggerRepositoryScan({
          path: { id: repoId },
          body: {
            assetPath: scanPath.trim(),
            scanner: scanDriver === '__policy__' ? undefined : scanDriver,
          },
        }),
      ),
    onSuccess: () => {
      setScanPath('');
      setScanDialogOpen(false);
      toast.success(t('toast.triggered'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'scans'] });
      void qc.invalidateQueries({ queryKey: ['jobs'] });
      invalidateAssetEvidence();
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
      invalidateAssetEvidence();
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
      invalidateAssetEvidence();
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
      setSbomParseErr(t('sec.invalidJson'));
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
        setSigParseErr(t('sec.invalidJson'));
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

  const scanStatusLabel = (status: VulnerabilityScan['status']) => {
    if (status === 'pending') return t('sec.status.pending');
    if (status === 'running') return t('sec.status.running');
    if (status === 'completed') return t('sec.status.completed');
    return t('sec.status.failed');
  };

  return (
    <Tabs.Root defaultValue="scans">
      <Tabs.List
        className="flex flex-wrap items-center gap-1 border-b px-4 py-2 md:px-6"
        style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
      >
        <AppSubTabTrigger value="scans">
          {t('sec.subTabPolicyScans')} ({scans.length})
        </AppSubTabTrigger>
        <AppSubTabTrigger value="licenses">{t('license.tab')}</AppSubTabTrigger>
        {canManageWaivers && (
          <AppSubTabTrigger value="allowlists">
            {t('sec.subTabAllowlists')} ({allowlists.length})
          </AppSubTabTrigger>
        )}
        <AppSubTabTrigger value="sboms">
          {t('sec.subTabSboms')} ({sboms.length})
        </AppSubTabTrigger>
        <AppSubTabTrigger value="signatures">
          {t('sec.subTabSignatures')} ({signatures.length})
        </AppSubTabTrigger>
      </Tabs.List>

      <Tabs.Content value="licenses">
        <LicensePolicySection key={repoId} repoId={repoId} canEdit={canEditPolicy} />
      </Tabs.Content>

      {/* Sub-tab 1: Policy & Scans */}
      <Tabs.Content value="scans" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
        <section className="max-w-6xl space-y-4 px-4 py-5 md:px-6" style={{ borderColor: 'var(--border-subtle)' }}>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <ShieldCheck className="h-4 w-4" style={{ color: 'var(--accent)' }} />
                  {t('sec.policyTitle')}
                </h2>
                <StatusBadge tone="info" dot={false} className="tabular-nums font-mono text-[10px]">
                  {t('sec.policyRevisionBadge', { rev: policyQuery.data?.policyRevision ?? 0 })}
                </StatusBadge>
              </div>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('sec.policyHint')}
              </p>
            </div>
            {canEditPolicy && (
              <div className="flex items-center gap-2">
                {policySaved && (
                  <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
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
                borderColor: 'var(--status-info-border)',
                backgroundColor: 'var(--status-info-bg)',
                color: 'var(--status-info-text)',
              }}
            >
              {t('sec.groupPolicyEditNote')}
            </div>
          )}

          <div className="grid max-w-4xl grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <AppSelect
              label={t('sec.scannerDriver')}
              value={scannerMode}
              disabled={!canEditPolicy}
              onValueChange={(v) => {
                if (v === 'builtin' || v === 'trivy' || v === 'grype_local' || v === 'grype_sidecar') {
                  setScannerMode(v);
                }
              }}
              options={[
                { value: 'builtin', label: t('sec.scannerBuiltin') },
                { value: 'trivy', label: t('sec.scannerTrivyLocal') },
                { value: 'grype_local', label: t('sec.scannerGrypeLocal') },
                { value: 'grype_sidecar', label: t('sec.scannerGrypeSidecar') },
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
            {isGroup ? (
              <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                <AppSwitch
                  checked={groupScanReuse}
                  disabled={!canEditPolicy}
                  onCheckedChange={setGroupScanReuse}
                  label={t('sec.groupScanReuse')}
                  description={t('sec.groupScanReuseHint')}
                />
              </div>
            ) : (
              <div className="rounded-md border px-3 py-2.5" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                <AppSwitch
                  checked={scanOnPublish}
                  disabled={!canEditPolicy}
                  onCheckedChange={setScanOnPublish}
                  label={t('sec.scanOnPublish')}
                  description={t('sec.scanOnPublishHint')}
                />
              </div>
            )}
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

          {/* Ignored Vulnerability IDs Chip Editor */}
          <div
            className="max-w-4xl space-y-2.5 rounded-lg border p-3.5"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                  {t('sec.ignoredVulnsLabel')}
                </div>
                <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.ignoredVulnsHint')}
                </p>
              </div>
              <div className="flex items-center gap-2">
                <span className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {ignoredVulns.length} / {MAX_IGNORED_VULN_IDS}
                </span>
                {canEditPolicy && ignoredVulns.length > 0 && (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setIgnoredVulns([]);
                      setIgnoredVulnError('');
                    }}
                  >
                    {t('sec.ignoredVulnsClear')}
                  </Button>
                )}
              </div>
            </div>

            {canEditPolicy && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  handleAddIgnoredVuln();
                }}
                className="flex flex-wrap items-start gap-2"
              >
                <div className="min-w-[220px] flex-1">
                  <TextInput
                    value={ignoredVulnDraft}
                    onChange={(v) => {
                      setIgnoredVulnDraft(v);
                      setIgnoredVulnError('');
                    }}
                    placeholder={t('sec.ignoredVulnsPlaceholder')}
                  />
                </div>
                <Button
                  type="submit"
                  size="sm"
                  variant="secondary"
                  disabled={!ignoredVulnDraft.trim() || ignoredVulns.length >= MAX_IGNORED_VULN_IDS}
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t('sec.ignoredVulnsAdd')}
                </Button>
              </form>
            )}

            {ignoredVulnError && (
              <div className="text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
                {ignoredVulnError}
              </div>
            )}

            {ignoredVulns.length === 0 ? (
              <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('sec.ignoredVulnsEmpty')}
              </div>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {ignoredVulns.map((cve) => (
                  <span
                    key={cve}
                    className="inline-flex items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px]"
                    style={{
                      borderColor: 'var(--border-strong)',
                      backgroundColor: 'var(--bg-surface)',
                      color: 'var(--text-primary)',
                    }}
                  >
                    <span>{cve}</span>
                    {canEditPolicy && (
                      <button
                        type="button"
                        onClick={() => setIgnoredVulns((prev) => prev.filter((item) => item !== cve))}
                        className="cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                        style={{ color: 'var(--text-muted)' }}
                        aria-label={`${t('common.delete')} ${cve}`}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    )}
                  </span>
                ))}
              </div>
            )}
          </div>

          {savePolicyMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {savePolicyMut.error.message}
            </div>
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
              <>
                <Button size="sm" variant="secondary" disabled={assetOptions.length === 0} onClick={() => setScanDialogOpen(true)}>
                  <ScanSearch className="h-3.5 w-3.5" />
                  {t('sec.triggerBtn')}
                </Button>
                <Modal open={scanDialogOpen} onOpenChange={setScanDialogOpen} title={t('sec.triggerBtn')} size="lg">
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
                      searchable
                      options={assetOptions}
                    />
                    <AppSelect
                      label={t('sec.triggerScanner')}
                      value={scanDriver}
                      onValueChange={(v) => {
                        if (v === '__policy__' || v === 'builtin' || v === 'trivy' || v === 'grype' || v === 'sidecar') {
                          setScanDriver(v);
                        }
                      }}
                      options={[
                        { value: '__policy__', label: t('sec.scanTriggerPolicyDefault') },
                        { value: 'sidecar', label: t('sec.scannerGrypeSidecar') },
                        { value: 'grype', label: t('sec.scannerGrypeLocal') },
                        { value: 'trivy', label: t('sec.scannerTrivyLocal') },
                        { value: 'builtin', label: t('sec.scannerBuiltin') },
                      ]}
                    />
                    {triggerScanMut.isError && (
                      <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
                        {triggerScanMut.error.message}
                      </div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Button type="button" variant="secondary" onClick={() => setScanDialogOpen(false)}>
                        {t('common.cancel')}
                      </Button>
                      <Button type="submit" variant="primary" disabled={!scanPath || triggerScanMut.isPending}>
                        <ScanSearch className="h-3.5 w-3.5" />
                        {triggerScanMut.isPending ? t('sec.triggering') : t('sec.triggerBtn')}
                      </Button>
                    </div>
                  </form>
                </Modal>
              </>
            )}
          </div>

          <div className="lin-records overflow-x-auto">
            <table className="w-full text-left text-[13px]">
              <thead className="border-b text-[11px] font-medium uppercase tracking-wider" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                <tr>
                  <th className="w-8 px-4 py-2" />
                  <th className="whitespace-nowrap px-4 py-2">{t('sec.colAsset')}</th>
                  <th className="whitespace-nowrap px-4 py-2">{t('sec.colScanner')}</th>
                  <th className="whitespace-nowrap px-4 py-2">{t('sec.colStatus')}</th>
                  <th className="whitespace-nowrap px-4 py-2">{t('sec.colSummary')}</th>
                  <th className="whitespace-nowrap px-6 py-2">{t('sec.colScanned')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {scans.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="p-0">
                      <EmptyState compact icon={<ScanSearch className="h-4 w-4" />} title={t('sec.scansEmpty')} />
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
                              <span className="min-w-0 break-all font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                                {scan.assetPath}
                              </span>
                              <CopyButton value={scan.assetPath} />
                            </div>
                            <div className="flex items-center gap-1 font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                              <span>{scan.sha256.slice(0, 16)}…</span>
                              <CopyButton value={scan.sha256} />
                            </div>
                          </td>
                          <td data-label={t('sec.colScanner')} className="px-4 py-2.5">
                            <div className="flex flex-wrap items-center gap-1.5">
                              {scan.scanner === 'sidecar' ? (
                                <StatusBadge tone="info" dot={false} className="font-mono text-[10px]">
                                  <Server className="h-2.5 w-2.5" />
                                  {t('sec.scanSidecarBadge')}
                                </StatusBadge>
                              ) : (
                                <span className="font-mono" style={{ color: 'var(--text-secondary)' }}>
                                  {scan.scanner}
                                </span>
                              )}
                              <span
                                className="tabular-nums rounded border px-1.5 py-0.25 font-mono text-[10px]"
                                style={{
                                  borderColor: 'var(--border-subtle)',
                                  backgroundColor: 'var(--bg-subtle)',
                                  color: 'var(--text-muted)',
                                }}
                              >
                                {t('sec.scanRevBadge', { rev: scan.policyRevision })}
                              </span>
                              {scan.reused && (
                                <StatusBadge tone="success" dot={false} className="text-[10px]">
                                  <Repeat2 className="h-2.5 w-2.5" />
                                  {t('sec.scanReusedBadge')}
                                </StatusBadge>
                              )}
                            </div>
                            {(scan.scannerEngine || scan.scannerDbVersion) && (
                              <div className="mt-0.5 font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                                {[
                                  scan.scannerEngine
                                    ? scan.scannerEngineVersion
                                      ? `${scan.scannerEngine} ${scan.scannerEngineVersion}`
                                      : scan.scannerEngine
                                    : '',
                                  scan.scannerDbVersion ? `DB ${scan.scannerDbVersion}` : '',
                                ]
                                  .filter(Boolean)
                                  .join(' · ')}
                              </div>
                            )}
                          </td>
                          <td data-label={t('sec.colStatus')} className="whitespace-nowrap px-4 py-2.5">
                            <StatusBadge
                              variant="dot"
                              tone={SCAN_STATUS_TONE[scan.status]}
                              pulse={scan.status === 'running'}
                            >
                              {scanStatusLabel(scan.status)}
                            </StatusBadge>
                          </td>
                          <td data-label={t('sec.colSummary')} className="px-4 py-2.5">
                            {scan.status === 'failed' ? (
                              <span style={{ color: 'var(--status-danger-text)' }}>
                                {scan.errorMessage || t('sec.status.failed')}
                              </span>
                            ) : totalFindings === 0 ? (
                              <StatusBadge tone="success" dot={false}>
                                {t('sec.scanClean')}
                              </StatusBadge>
                            ) : (
                              <div className="flex flex-wrap gap-1 font-mono text-[10px]">
                                {scan.criticalCount > 0 && <StatusBadge tone="danger" dot={false}>C:{scan.criticalCount}</StatusBadge>}
                                {scan.highCount > 0 && <StatusBadge tone="warning" dot={false}>H:{scan.highCount}</StatusBadge>}
                                {scan.mediumCount > 0 && <StatusBadge tone="info" dot={false}>M:{scan.mediumCount}</StatusBadge>}
                                {scan.lowCount > 0 && <StatusBadge tone="neutral" dot={false}>L:{scan.lowCount}</StatusBadge>}
                              </div>
                            )}
                          </td>
                          <td data-label={t('sec.colScanned')} className="tabular-nums whitespace-nowrap px-6 py-2.5" style={{ color: 'var(--text-muted)' }}>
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
                                        <StatusBadge tone={SEVERITY_TONE[f.severity]} dot={false} className="font-mono uppercase">
                                          {f.severity}
                                        </StatusBadge>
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
                                          <span style={{ color: 'var(--status-success-text)' }}>→ {f.fixedVersion}</span>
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
      {canManageWaivers && (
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
            <Button size="sm" variant="primary" onClick={() => setAllowDialogOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('sec.allowAddBtn')}
            </Button>
            <Modal open={allowDialogOpen} onOpenChange={setAllowDialogOpen} title={t('sec.allowAddBtn')} size="lg">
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
                  searchable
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
                <TextInput label={t('sec.allowSha')} value={allowSha} onChange={setAllowSha} placeholder="sha256..." />
                <TextInput label={t('sec.allowReason')} value={allowReason} onChange={setAllowReason} required placeholder={t('sec.allowReasonPlaceholder')} />
                {createAllowMut.isError && (
                  <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
                    {createAllowMut.error.message}
                  </div>
                )}
                <div className="flex justify-end gap-2 pt-1">
                  <Button type="button" variant="secondary" onClick={() => setAllowDialogOpen(false)}>
                    {t('common.cancel')}
                  </Button>
                  <Button type="submit" variant="primary" disabled={!allowReason.trim() || createAllowMut.isPending}>
                    <ShieldAlert className="h-3.5 w-3.5" />
                    {t('sec.allowAddBtn')}
                  </Button>
                </div>
              </form>
            </Modal>
          </div>

          <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {allowlists.length === 0 ? (
              <EmptyState compact icon={<ShieldAlert className="h-4 w-4" />} title={t('sec.allowEmpty')} />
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
                      className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
          {canAttachEvidence && (
            <>
              <Button size="sm" variant="primary" disabled={assetOptions.length === 0} onClick={() => setSbomDialogOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                {t('sec.sbomAttachBtn')}
              </Button>
              <Modal open={sbomDialogOpen} onOpenChange={setSbomDialogOpen} title={t('sec.sbomAttachBtn')} size="lg">
                <form onSubmit={handleSbomSubmit} className="space-y-3.5">
                  <AppSelect
                    label={t('sec.triggerPath')}
                    value={sbomPath}
                    onValueChange={setSbomPath}
                    placeholder={t('sec.selectAsset')}
                    searchable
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
                  <Textarea
                    label={t('sec.sbomDoc')}
                    value={sbomJson}
                    onChange={setSbomJson}
                    rows={5}
                    mono
                    placeholder='{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}'
                  />
                  {(sbomParseErr || upsertSbomMut.isError) && (
                    <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
                      {sbomParseErr || upsertSbomMut.error?.message}
                    </div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Button type="button" variant="secondary" onClick={() => setSbomDialogOpen(false)}>
                      {t('common.cancel')}
                    </Button>
                    <Button type="submit" variant="primary" disabled={!sbomPath || !sbomJson.trim() || upsertSbomMut.isPending}>
                      <FileCode2 className="h-3.5 w-3.5" />
                      {t('sec.sbomAttachBtn')}
                    </Button>
                  </div>
                </form>
              </Modal>
            </>
          )}
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {sboms.length === 0 ? (
            <EmptyState compact icon={<FileCode2 className="h-4 w-4" />} title={t('sec.sbomEmpty')} />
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
                  {canAttachEvidence && (
                    <button
                      type="button"
                      onClick={() => setPendingDeleteSbom({ id: sb.id, label: sb.assetPath })}
                      className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
          {canAttachEvidence && (
            <>
              <Button size="sm" variant="primary" disabled={assetOptions.length === 0} onClick={() => setSigDialogOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                {t('sec.sigAttachBtn')}
              </Button>
              <Modal open={sigDialogOpen} onOpenChange={setSigDialogOpen} title={t('sec.sigAttachBtn')} size="lg">
                <form onSubmit={handleSigSubmit} className="space-y-3.5">
                  <AppSelect
                    label={t('sec.triggerPath')}
                    value={sigPath}
                    onValueChange={setSigPath}
                    placeholder={t('sec.selectAsset')}
                    searchable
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
                  <Textarea
                    label={t('sec.sigValue')}
                    value={sigValue}
                    onChange={setSigValue}
                    rows={3}
                    mono
                    required
                    placeholder="Base64 signature or -----BEGIN PGP SIGNATURE-----"
                  />
                  <Textarea
                    label={t('sec.sigPayload')}
                    value={sigPayloadJson}
                    onChange={setSigPayloadJson}
                    rows={3}
                    mono
                    placeholder='{"critical":{"image":{"docker-manifest-digest":"sha256:..."},"type":"cosign container image signature"}}'
                  />
                  <TextInput label={t('sec.sigPubKey')} value={sigPubKey} onChange={setSigPubKey} placeholder="-----BEGIN PUBLIC KEY-----" />
                  {(sigParseErr || attachSigMut.isError) && (
                    <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
                      {sigParseErr || attachSigMut.error?.message}
                    </div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Button type="button" variant="secondary" onClick={() => setSigDialogOpen(false)}>
                      {t('common.cancel')}
                    </Button>
                    <Button type="submit" variant="primary" disabled={!sigPath || !sigValue.trim() || attachSigMut.isPending}>
                      <ShieldCheck className="h-3.5 w-3.5" />
                      {t('sec.sigAttachBtn')}
                    </Button>
                  </div>
                </form>
              </Modal>
            </>
          )}
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {signatures.length === 0 ? (
            <EmptyState compact icon={<ShieldCheck className="h-4 w-4" />} title={t('sec.sigEmpty')} />
          ) : (
            signatures.map((sig) => (
              <div key={sig.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>{sig.assetPath}</span>
                  <CopyButton value={sig.assetPath} />
                  <span className="rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                    {sig.scheme}
                  </span>
                  <StatusBadge variant="dot" tone={sig.verified ? 'success' : 'danger'}>
                    {sig.verified ? t('sec.sigVerified') : t('sec.sigFailed')}
                  </StatusBadge>
                  {sig.verifyError && (
                    <span className="text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
                      {sig.verifyError}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <span className="font-mono">{sig.sha256.slice(0, 16)}…</span>
                  <CopyButton value={sig.sha256} />
                  <span className="tabular-nums">{formatDate(sig.createdAt)}</span>
                  {canAttachEvidence && (
                    <button
                      type="button"
                      onClick={() => setPendingDeleteSig({ id: sig.id, label: `${sig.assetPath} (${sig.scheme})` })}
                      className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
