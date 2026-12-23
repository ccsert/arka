CREATE TABLE IF NOT EXISTS report_preferences (
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    revision bigint NOT NULL DEFAULT 1,
    home text NOT NULL DEFAULT '',
    favorites text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE IF NOT EXISTS team_report_homes (
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    revision bigint NOT NULL DEFAULT 1,
    path text NOT NULL DEFAULT '',
    PRIMARY KEY (repo_id, team_id)
);
