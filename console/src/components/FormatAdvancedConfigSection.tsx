import { useEffect, useState } from 'react';
import { Check, Info, KeyRound, Plus, SlidersHorizontal, Trash2 } from 'lucide-react';
import type { Repository, RepositoryFormatConfig, RepositoryPublishKey, User } from '../client/types.gen';
import { useI18n } from '../lib/i18n';
import {
  APT_REFRESH_MAX_SECONDS,
  APT_REFRESH_PRESETS,
  APT_VALIDITY_MAX_SECONDS,
  buildAptFormatConfig,
  buildOhpmFormatConfig,
  buildRpmFormatConfig,
  computeAptAutoValiditySeconds,
  isM4AdvancedConfigFormat,
  MAX_OHPM_PUBLISH_KEYS,
  RPM_REPODATA_DEPTH_MAX,
  RPM_REPODATA_DEPTH_MIN,
  validateAptFormatConfig,
  validateOhpmPublishKeys,
  validateRpmFormatConfig,
} from '../lib/m4Payloads';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { NumberInput } from './ui/NumberInput';
import { AppSelect } from './ui/Select';
import { StatusBadge } from './ui/StatusBadge';
import { Textarea } from './ui/Textarea';

export function FormatAdvancedConfigSection({
  repo,
  isAdmin,
  users,
  saving,
  onSave,
}: {
  repo: Repository;
  isAdmin: boolean;
  users: readonly User[];
  saving: boolean;
  onSave: (formatConfig: RepositoryFormatConfig, onDone: () => void) => void;
}) {
  const { t } = useI18n();
  const [saved, setSaved] = useState(false);
  const [formError, setFormError] = useState('');

  // RPM state
  const [repodataDepth, setRepodataDepth] = useState<number>(repo.formatConfig?.repodataDepth ?? 0);

  // APT state
  const [aptRefresh, setAptRefresh] = useState<number>(repo.formatConfig?.aptSignatureRefreshSeconds ?? 0);
  const [aptValidity, setAptValidity] = useState<number>(repo.formatConfig?.aptSignatureValiditySeconds ?? 0);

  // OHPM state
  const [ohpmKeys, setOhpmKeys] = useState<RepositoryPublishKey[]>(
    () => (repo.formatConfig?.ohpmPublishKeys ?? []).map((k) => ({ ...k })),
  );

  useEffect(() => {
    setRepodataDepth(repo.formatConfig?.repodataDepth ?? 0);
    setAptRefresh(repo.formatConfig?.aptSignatureRefreshSeconds ?? 0);
    setAptValidity(repo.formatConfig?.aptSignatureValiditySeconds ?? 0);
    setOhpmKeys((repo.formatConfig?.ohpmPublishKeys ?? []).map((k) => ({ ...k })));
    setFormError('');
  }, [repo.id, repo.formatConfig]);

  if (!isM4AdvancedConfigFormat(repo.format)) {
    return null;
  }

  const format = repo.format;
  const autoValidity = computeAptAutoValiditySeconds(aptRefresh);
  const boundKeyCount = repo.formatConfig?.ohpmPublishKeys?.length ?? 0;

  const handleSave = () => {
    setFormError('');
    setSaved(false);

    if (format === 'rpm') {
      const err = validateRpmFormatConfig(repodataDepth);
      if (err) {
        setFormError(t('formatCfg.rpmDepthInvalid'));
        return;
      }
      onSave(buildRpmFormatConfig(repodataDepth), () => {
        setSaved(true);
        setTimeout(() => setSaved(false), 2500);
      });
      return;
    }

    if (format === 'apt') {
      const err = validateAptFormatConfig({
        aptSignatureRefreshSeconds: aptRefresh,
        aptSignatureValiditySeconds: aptValidity,
      });
      if (err === 'refresh_out_of_range') {
        setFormError(t('formatCfg.aptErrRefreshRange'));
        return;
      }
      if (err === 'validity_requires_refresh') {
        setFormError(t('formatCfg.aptErrValidityNeedsRefresh'));
        return;
      }
      if (err === 'validity_must_exceed_refresh') {
        setFormError(t('formatCfg.aptErrValidityMustExceed'));
        return;
      }
      if (err === 'validity_out_of_range') {
        setFormError(t('formatCfg.aptErrValidityRange'));
        return;
      }
      onSave(
        buildAptFormatConfig({
          aptSignatureRefreshSeconds: aptRefresh,
          aptSignatureValiditySeconds: aptValidity,
        }),
        () => {
          setSaved(true);
          setTimeout(() => setSaved(false), 2500);
        },
      );
      return;
    }

    // OHPM
    const err = validateOhpmPublishKeys(ohpmKeys);
    if (err === 'too_many_keys') {
      setFormError(t('formatCfg.ohpmErrTooMany'));
      return;
    }
    if (err === 'invalid_publish_id') {
      setFormError(t('formatCfg.ohpmErrInvalidId'));
      return;
    }
    if (err === 'duplicate_publish_id') {
      setFormError(t('formatCfg.ohpmErrDupId'));
      return;
    }
    if (err === 'missing_user_id') {
      setFormError(t('formatCfg.ohpmErrMissingUser'));
      return;
    }
    if (err === 'missing_public_key') {
      setFormError(t('formatCfg.ohpmErrMissingKey'));
      return;
    }
    if (err === 'public_key_too_large') {
      setFormError(t('formatCfg.ohpmErrKeyTooLarge'));
      return;
    }

    onSave(buildOhpmFormatConfig(ohpmKeys), () => {
      setSaved(true);
      setTimeout(() => setSaved(false), 2500);
    });
  };

  return (
    <section
      className="min-w-0 space-y-4 px-4 py-5 sm:px-6"
      style={{ borderColor: 'var(--border-subtle)' }}
      data-testid="format-advanced-config-section"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
            <SlidersHorizontal className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
            <span>
              {t('formatCfg.sectionTitle')} ·{' '}
              {format === 'rpm'
                ? t('formatCfg.rpmTitle')
                : format === 'apt'
                  ? t('formatCfg.aptTitle')
                  : t('formatCfg.ohpmTitle')}
            </span>
          </div>
        </div>
        {format === 'ohpm' && (
          <StatusBadge tone={boundKeyCount > 0 ? 'success' : 'neutral'} dot={false}>
            {boundKeyCount > 0
              ? t('formatCfg.ohpmStatusConfigured', { count: boundKeyCount })
              : t('formatCfg.ohpmStatusUnconfigured')}
          </StatusBadge>
        )}
      </div>

      {format === 'rpm' && (
        <div className="space-y-3">
          <div className="max-w-xs">
            <NumberInput
              label={t('formatCfg.rpmDepthLabel')}
              value={repodataDepth}
              onChange={(v) => {
                setRepodataDepth(v);
                setFormError('');
              }}
              min={RPM_REPODATA_DEPTH_MIN}
              max={RPM_REPODATA_DEPTH_MAX}
              step={1}
            />
          </div>
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('formatCfg.rpmDepthHint')}
          </p>
          <div className="flex flex-wrap gap-1.5 font-mono text-[11px]">
            {[
              { depth: 0, label: t('formatCfg.rpmDepthExample0') },
              { depth: 1, label: t('formatCfg.rpmDepthExample1') },
              { depth: 2, label: t('formatCfg.rpmDepthExample2') },
            ].map((ex) => {
              const active = repodataDepth === ex.depth;
              return (
                <button
                  key={ex.depth}
                  type="button"
                  onClick={() => {
                    setRepodataDepth(ex.depth);
                    setFormError('');
                  }}
                  className="cursor-pointer rounded border px-2 py-1 transition-colors"
                  style={{
                    borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
                    backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                    color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                  }}
                >
                  {ex.label}
                </button>
              );
            })}
          </div>
        </div>
      )}

      {format === 'apt' && (
        <div className="space-y-3.5">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <NumberInput
                label={t('formatCfg.aptRefreshLabel')}
                value={aptRefresh}
                onChange={(v) => {
                  setAptRefresh(v);
                  if (v === 0) setAptValidity(0);
                  setFormError('');
                }}
                min={0}
                max={APT_REFRESH_MAX_SECONDS}
                step={3600}
                unit="s"
              />
              <div className="flex flex-wrap gap-1.5">
                {APT_REFRESH_PRESETS.map((preset) => {
                  const active = aptRefresh === preset.seconds;
                  const label =
                    preset.key === 'off'
                      ? t('formatCfg.aptPresetOff')
                      : preset.key === '12h'
                        ? t('formatCfg.aptPreset12h')
                        : t('formatCfg.aptPreset24h');
                  return (
                    <button
                      key={preset.key}
                      type="button"
                      onClick={() => {
                        setAptRefresh(preset.seconds);
                        if (preset.seconds === 0) setAptValidity(0);
                        setFormError('');
                      }}
                      className="cursor-pointer rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors"
                      style={{
                        borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
                        backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                        color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                      }}
                    >
                      {label}
                    </button>
                  );
                })}
              </div>
              <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('formatCfg.aptRefreshHint')}
              </p>
            </div>

            <div className="space-y-2">
              <NumberInput
                label={t('formatCfg.aptValidityLabel')}
                value={aptValidity}
                onChange={(v) => {
                  setAptValidity(v);
                  setFormError('');
                }}
                min={0}
                max={APT_VALIDITY_MAX_SECONDS}
                step={3600}
                unit="s"
                disabled={aptRefresh === 0}
              />
              <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('formatCfg.aptValidityHint')}
              </p>
              {aptRefresh > 0 && aptValidity === 0 && (
                <div
                  className="tabular-nums rounded border px-2.5 py-1.5 text-[11px]"
                  style={{
                    borderColor: 'var(--status-info-border)',
                    backgroundColor: 'var(--status-info-bg)',
                    color: 'var(--status-info-text)',
                  }}
                >
                  {t('formatCfg.aptAutoValidityNote', {
                    seconds: autoValidity,
                    hours: Math.round(autoValidity / 3600),
                  })}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {format === 'ohpm' && (
        <div className="space-y-3">
          <div
            className="flex items-start gap-2 rounded-md border px-3 py-2 text-xs leading-relaxed"
            style={{
              backgroundColor: 'var(--status-info-bg)',
              borderColor: 'var(--status-info-border)',
              color: 'var(--status-info-text)',
            }}
          >
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{t('formatCfg.ohpmLoginNote', { name: repo.name })}</span>
          </div>

          {!isAdmin ? (
            <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('formatCfg.ohpmAdminOnlyHint')}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="tabular-nums text-xs" style={{ color: 'var(--text-secondary)' }}>
                  {ohpmKeys.length} / {MAX_OHPM_PUBLISH_KEYS}
                </span>
                <div className="flex items-center gap-2">
                  {ohpmKeys.length > 0 && (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        setOhpmKeys([]);
                        setFormError('');
                      }}
                    >
                      {t('formatCfg.ohpmClearKeys')}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={ohpmKeys.length >= MAX_OHPM_PUBLISH_KEYS}
                    onClick={() => {
                      setOhpmKeys((prev) => [...prev, { publishId: '', userId: '', publicKey: '' }]);
                      setFormError('');
                    }}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    {t('formatCfg.ohpmAddKey')}
                  </Button>
                </div>
              </div>

              {ohpmKeys.length === 0 ? (
                <div
                  className="rounded-md border px-3.5 py-3 text-xs"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    backgroundColor: 'var(--bg-subtle)',
                    color: 'var(--text-muted)',
                  }}
                >
                  {t('formatCfg.ohpmEmpty')}
                </div>
              ) : (
                <div className="space-y-3">
                  {ohpmKeys.map((entry, idx) => (
                    <div
                      key={idx}
                      className="space-y-2.5 rounded-lg border p-3.5"
                      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                          <KeyRound className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                          <span>#{idx + 1}</span>
                        </span>
                        <button
                          type="button"
                          onClick={() => {
                            setOhpmKeys((prev) => prev.filter((_, i) => i !== idx));
                            setFormError('');
                          }}
                          className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                          aria-label={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <TextInput
                          label={t('formatCfg.ohpmPublishId')}
                          value={entry.publishId}
                          onChange={(val) => {
                            setOhpmKeys((prev) =>
                              prev.map((item, i) => (i === idx ? { ...item, publishId: val } : item)),
                            );
                            setFormError('');
                          }}
                          placeholder="harmony-ci-bot"
                        />
                        {users.length > 0 ? (
                          <AppSelect
                            searchable
                            label={t('formatCfg.ohpmUserId')}
                            value={entry.userId}
                            onValueChange={(val) => {
                              setOhpmKeys((prev) =>
                                prev.map((item, i) => (i === idx ? { ...item, userId: val } : item)),
                              );
                              setFormError('');
                            }}
                            placeholder={t('repoDetail.grantsSelectUser')}
                            options={users.map((u) => ({
                              value: u.id,
                              label: u.username,
                              description: u.displayName || u.role,
                            }))}
                          />
                        ) : (
                          <TextInput
                            label={t('formatCfg.ohpmUserId')}
                            value={entry.userId}
                            onChange={(val) => {
                              setOhpmKeys((prev) =>
                                prev.map((item, i) => (i === idx ? { ...item, userId: val } : item)),
                              );
                              setFormError('');
                            }}
                            placeholder="user UUID"
                          />
                        )}
                      </div>
                      <Textarea
                        label={t('formatCfg.ohpmPublicKey')}
                        value={entry.publicKey}
                        onChange={(val) => {
                          setOhpmKeys((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, publicKey: val } : item)),
                          );
                          setFormError('');
                        }}
                        rows={3}
                        placeholder="-----BEGIN PUBLIC KEY-----&#10;MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A...&#10;-----END PUBLIC KEY-----"
                        className="font-mono text-[11px]"
                      />
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {formError && (
        <div
          className="rounded-md border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          {formError}
        </div>
      )}

      {(format !== 'ohpm' || isAdmin) && (
        <div className="flex items-center gap-3">
          <Button type="button" variant="primary" disabled={saving} onClick={handleSave}>
            {saving ? t('common.saving') : t('common.save')}
          </Button>
          {saved && (
            <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
              <Check className="h-3.5 w-3.5" />
              {t('formatCfg.saved')}
            </span>
          )}
        </div>
      )}
    </section>
  );
}
