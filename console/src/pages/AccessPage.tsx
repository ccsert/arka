import { useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useQuery } from '@tanstack/react-query';
import {
  listContentSelectors,
  listLdapProviders,
  listMyTokens,
  listOidcProviders,
  listTeams,
  listUsers,
  listWorkloadOidcProviders,
} from '../client/sdk.gen';
import { ContentSelectorsTab } from '../components/ContentSelectorsTab';
import { SsoLdapTab } from '../components/SsoLdapTab';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { canManageContentSelectors, isPlatformAdmin } from '../lib/m2Payloads';

import { AccessTeamsTab } from './access/AccessTeamsTab';
import { AccessTokensTab } from './access/AccessTokensTab';
import { AccessUsersTab } from './access/AccessUsersTab';
import { ChangePassword } from './access/ChangePassword';
import { WorkloadOidcTab } from './access/WorkloadOidcTab';

export function AccessPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = isPlatformAdmin(principal);
  const canSelectors = canManageContentSelectors(principal);

  const rawTab = searchParams.get('tab') ?? 'tokens';
  const activeTab =
    rawTab === 'selectors' && canSelectors
      ? 'selectors'
      : rawTab === 'teams' && isAdmin
        ? 'teams'
        : rawTab === 'users' && isAdmin
          ? 'users'
          : (rawTab === 'sso' || rawTab === 'identity') && isAdmin
            ? 'sso'
            : rawTab === 'workload-oidc' && isAdmin
              ? 'workload-oidc'
              : 'tokens';

  const handleTabChange = (nextTab: string) => {
    const next = new URLSearchParams(searchParams);
    if (nextTab === 'tokens') next.delete('tab');
    else next.set('tab', nextTab);
    setSearchParams(next, { replace: true });
  };
  const tokensQuery = useQuery({
    queryKey: ['tokens'],
    queryFn: async () => unwrap(await listMyTokens()),
  });

  const selectorsCountQuery = useQuery({
    queryKey: ['security', 'content-selectors'],
    enabled: canSelectors,
    queryFn: async () => unwrap(await listContentSelectors()),
  });

  const usersQuery = useQuery({
    queryKey: ['users'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listUsers()),
  });

  const teamsQuery = useQuery({
    queryKey: ['teams'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listTeams()),
  });

  const oidcCountQuery = useQuery({
    queryKey: ['oidc', 'providers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const ldapCountQuery = useQuery({
    queryKey: ['ldap', 'providers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listLdapProviders()),
  });

  const workloadOidcCountQuery = useQuery({
    queryKey: ['workload-oidc', 'providers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listWorkloadOidcProviders()),
  });

  const tokens = tokensQuery.data?.items ?? [];
  const teams = teamsQuery.data?.items ?? [];
  const users = usersQuery.data?.items ?? [];
  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('access.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('access.subtitle')}
          </p>
        </div>

        <ChangePassword />
      </div>

      <Tabs.Root value={activeTab} onValueChange={handleTabChange}>
        <AppTabsList>
          <AppTabTrigger value="tokens">
            {t('access.myTokens')} ({tokens.length})
          </AppTabTrigger>
          {canSelectors && (
            <AppTabTrigger value="selectors">
              {t('access.tabSelectors')} ({selectorsCountQuery.data?.items?.length ?? 0})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="teams">
              {t('access.tabTeams')} ({teams.length})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="users">
              {t('access.users')} ({users.length})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="sso">
              {t('access.tabSso')} ({(oidcCountQuery.data?.items?.length ?? 0) + (ldapCountQuery.data?.items?.length ?? 0)})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="workload-oidc">
              {t('access.tabWorkloadOidc')} ({workloadOidcCountQuery.data?.items?.length ?? 0})
            </AppTabTrigger>
          )}
        </AppTabsList>

        <AccessTokensTab tokensQuery={tokensQuery} username={principal?.username ?? '<USERNAME>'} />

        {/* Tab: Content Selectors */}
        {canSelectors && (
          <Tabs.Content value="selectors">
            <ContentSelectorsTab />
          </Tabs.Content>
        )}

        {isAdmin && <AccessTeamsTab teamsQuery={teamsQuery} users={users} />}
        {isAdmin && <AccessUsersTab usersQuery={usersQuery} currentUserId={principal?.userId} />}

        {/* Tab 4: SSO & LDAP (Admin-only) */}
        {isAdmin && (
          <Tabs.Content value="sso">
            <SsoLdapTab />
          </Tabs.Content>
        )}

        {/* Tab 5: CI Workload OIDC (Admin-only) */}
        {isAdmin && <WorkloadOidcTab users={users} />}
      </Tabs.Root>
    </div>
  );
}
