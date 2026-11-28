import { useState, type FormEvent } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Lock } from 'lucide-react';
import { changeMyPassword } from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { useToast } from '../../components/ui/Toast';
import { unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

export function ChangePassword() {
  const { t } = useI18n();
  const toast = useToast();
  const [passwordDialogOpen, setPasswordDialogOpen] = useState(false);
  // Change own password form
  const [currentPassword, setCurrentPassword] = useState('');
  const [nextPassword, setNextPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [passwordFormErr, setPasswordFormErr] = useState('');

  const changePwdMut = useMutation({
    mutationFn: async () =>
      unwrapVoid(
        await changeMyPassword({
          body: {
            currentPassword,
            newPassword: nextPassword,
          },
        }),
      ),
    onSuccess: () => {
      setCurrentPassword('');
      setNextPassword('');
      setConfirmPassword('');
      setPasswordFormErr('');
      setPasswordDialogOpen(false);
      toast.success(t('access.passwordChanged'));
    },
    onError: (err) => toast.apiError(err),
  });

  return (
    <>
      <Button
        size="sm"
        variant="secondary"
        onClick={() => {
          setPasswordFormErr('');
          setPasswordDialogOpen(true);
        }}
      >
        <Lock className="h-3.5 w-3.5" />
        {t('access.changePassword')}
      </Button>

      <Modal
        open={passwordDialogOpen}
        onOpenChange={(open) => {
          setPasswordDialogOpen(open);
          if (!open) {
            setCurrentPassword('');
            setNextPassword('');
            setConfirmPassword('');
            setPasswordFormErr('');
          }
        }}
        title={t('access.changePassword')}
        size="sm"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (nextPassword !== confirmPassword) {
              setPasswordFormErr(t('access.passwordMismatch'));
              return;
            }
            setPasswordFormErr('');
            changePwdMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('access.currentPassword')}
            type="password"
            value={currentPassword}
            onChange={setCurrentPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('access.newPassword')}
            type="password"
            value={nextPassword}
            onChange={setNextPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('access.confirmPassword')}
            type="password"
            value={confirmPassword}
            onChange={setConfirmPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          {(passwordFormErr || changePwdMut.isError) && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {passwordFormErr || changePwdMut.error?.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setPasswordDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={changePwdMut.isPending}>
              {changePwdMut.isPending ? t('common.saving') : t('common.save')}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}
