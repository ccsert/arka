import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useMutation } from '@tanstack/react-query';
import { Compass, Lock, User } from 'lucide-react';
import { login } from '../client/sdk.gen';
import { Button, ThemeLangControls } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

export function LoginPage() {
  const { setToken } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');

  const loginMutation = useMutation({
    mutationFn: async () => unwrap(await login({ body: { username, password } })),
    onSuccess: (res) => {
      setToken(res.token);
      navigate('/', { replace: true });
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    loginMutation.mutate();
  };

  return (
    <div
      className="relative flex min-h-screen flex-col items-center justify-center px-4"
      style={{ backgroundColor: 'var(--bg-canvas)' }}
    >
      <div className="absolute top-5 right-6">
        <ThemeLangControls />
      </div>

      <div className="arka-elevated w-full max-w-md rounded-2xl p-7">
        <div className="mb-6 flex items-center gap-3.5">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-gradient-to-br from-blue-600 via-indigo-600 to-cyan-500 text-white shadow-lg shadow-blue-500/25">
            <svg viewBox="0 0 24 24" className="h-6 w-6" fill="none" stroke="currentColor" strokeWidth="2.1">
              <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" strokeLinejoin="round" />
              <path d="M12 22V12M3 7l9 5 9-5" strokeLinejoin="round" />
            </svg>
          </div>
          <div>
            <h1 className="text-lg font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
              {t('login.title')}
            </h1>
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('login.subtitle')}
            </p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <TextInput
            label={t('login.username')}
            value={username}
            onChange={setUsername}
            required
            leftIcon={<User className="h-4 w-4" />}
          />
          <TextInput
            label={t('login.password')}
            type="password"
            value={password}
            onChange={setPassword}
            required
            placeholder="arka-admin-dev"
            leftIcon={<Lock className="h-4 w-4" />}
          />

          {loginMutation.isError && (
            <div className="rounded-lg border border-rose-500/35 bg-rose-500/12 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">
              {loginMutation.error.message}
            </div>
          )}

          <Button
            type="submit"
            variant="primary"
            disabled={loginMutation.isPending}
            className="w-full h-10 text-sm"
          >
            {loginMutation.isPending ? t('login.submitting') : t('login.submit')}
          </Button>
        </form>

        <div
          className="mt-5 border-t pt-4 text-center"
          style={{ borderColor: 'var(--border-default)' }}
        >
          <Link
            to="/public"
            className="inline-flex items-center gap-1.5 text-xs font-medium text-blue-600 hover:text-blue-500 dark:text-blue-400"
          >
            <Compass className="h-3.5 w-3.5" />
            {t('login.backPublic')}
          </Link>
        </div>
      </div>
    </div>
  );
}
