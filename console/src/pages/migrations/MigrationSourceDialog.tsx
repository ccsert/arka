import { useState, type FormEvent } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Globe, KeyRound, Lock, User } from 'lucide-react';
import { createMigrationSource } from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import {
  isMigrationDriverValue,
  migrationDriverPlaceholder,
  type MigrationDriverValue,
} from '../../lib/v11Payloads';
import type { MigrationDriver } from '../../client/types.gen';

export function MigrationSourceDialog({ addDialogOpen, setAddDialogOpen, drivers, onSourceCreated }: {
  addDialogOpen: boolean;
  setAddDialogOpen: (open: boolean) => void;
  drivers: MigrationDriver[];
  onSourceCreated: (id: string) => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [name, setName] = useState('');
  const [driver, setDriver] = useState<MigrationDriverValue>('nexus3');
  const [baseUrl, setBaseUrl] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [bearerToken, setBearerToken] = useState('');
  const createSrcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createMigrationSource({
          body: {
            name: name.trim(),
            driver,
            baseUrl: baseUrl.trim(),
            username: username.trim() || undefined,
            password: password || undefined,
            bearerToken: bearerToken || undefined,
          },
        }),
      ),
    onSuccess: (created) => {
      setName('');
      setBaseUrl('');
      setUsername('');
      setPassword('');
      setBearerToken('');
      setAddDialogOpen(false);
      onSourceCreated(created.id);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const handleAddSource = (e: FormEvent) => {
    e.preventDefault();
    createSrcMut.mutate();
  };

  return (
    <Modal open={addDialogOpen} onOpenChange={setAddDialogOpen} title={t('mig.addTitle')} size="md">
      <form onSubmit={handleAddSource} className="space-y-3.5">
        <AppSelect
          label={t('mig.fieldDriver')}
          value={driver}
          onValueChange={(v) => {
            if (isMigrationDriverValue(v)) setDriver(v);
          }}
          options={drivers.map((d) => ({ value: d.driver, label: d.displayName }))}
        />
        <TextInput
          label={t('mig.fieldName')}
          value={name}
          onChange={setName}
          required
          placeholder="prod-source"
        />
        <TextInput
          label={t('mig.fieldBaseUrl')}
          type="url"
          value={baseUrl}
          onChange={setBaseUrl}
          required
          placeholder={migrationDriverPlaceholder(driver)}
          leftIcon={<Globe className="h-3.5 w-3.5" />}
        />
        <div className="grid grid-cols-2 gap-3">
          <TextInput
            label={t('mig.fieldUsername')}
            value={username}
            onChange={setUsername}
            placeholder="admin"
            leftIcon={<User className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('mig.fieldPassword')}
            type="password"
            value={password}
            onChange={setPassword}
            placeholder="••••••••"
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
        </div>
        <TextInput
          label={t('mig.fieldBearerToken')}
          type="password"
          value={bearerToken}
          onChange={setBearerToken}
          placeholder={t('mig.fieldBearerTokenPlaceholder')}
          leftIcon={<KeyRound className="h-3.5 w-3.5" />}
        />

        {createSrcMut.isError && (
          <div
            className="rounded-md border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {createSrcMut.error.message}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={() => setAddDialogOpen(false)}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" variant="primary" disabled={createSrcMut.isPending}>
            {createSrcMut.isPending ? t('common.creating') : t('mig.addBtn')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
