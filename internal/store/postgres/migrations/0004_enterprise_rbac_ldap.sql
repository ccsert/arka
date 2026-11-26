CREATE TABLE IF NOT EXISTS teams (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin', 'member')),
    external_groups TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS team_members (
    team_id UUID NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'oidc', 'ldap')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_team_members_user_id ON team_members (user_id);

ALTER TABLE repository_grants ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE repository_grants ADD COLUMN IF NOT EXISTS team_id UUID REFERENCES teams(id) ON DELETE CASCADE;
ALTER TABLE repository_grants ADD COLUMN IF NOT EXISTS path_prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE repository_grants DROP CONSTRAINT IF EXISTS repository_grants_user_id_repo_id_key;
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'repository_grants'::regclass AND conname = 'repository_grants_subject_check'
    ) THEN
        ALTER TABLE repository_grants ADD CONSTRAINT repository_grants_subject_check
            CHECK ((user_id IS NOT NULL AND team_id IS NULL) OR (user_id IS NULL AND team_id IS NOT NULL));
    END IF;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS idx_repository_grants_user_scope
    ON repository_grants (user_id, repo_id, path_prefix) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_repository_grants_team_scope
    ON repository_grants (team_id, repo_id, path_prefix) WHERE team_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_repository_grants_team_id ON repository_grants (team_id) WHERE team_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS ldap_providers (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    url TEXT NOT NULL,
    start_tls BOOLEAN NOT NULL DEFAULT FALSE,
    insecure_skip_verify BOOLEAN NOT NULL DEFAULT FALSE,
    bind_dn TEXT NOT NULL DEFAULT '',
    bind_password TEXT NOT NULL DEFAULT '',
    user_base_dn TEXT NOT NULL,
    user_filter TEXT NOT NULL DEFAULT '(|(uid=%s)(sAMAccountName=%s)(mail=%s))',
    username_attr TEXT NOT NULL DEFAULT 'uid',
    display_name_attr TEXT NOT NULL DEFAULT 'cn',
    email_attr TEXT NOT NULL DEFAULT 'mail',
    group_base_dn TEXT NOT NULL DEFAULT '',
    group_filter TEXT NOT NULL DEFAULT '(|(member=%s)(uniqueMember=%s)(memberUid=%s))',
    group_name_attr TEXT NOT NULL DEFAULT 'cn',
    default_role TEXT NOT NULL DEFAULT 'member' CHECK (default_role IN ('admin', 'member')),
    admin_groups TEXT[] NOT NULL DEFAULT '{}',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
