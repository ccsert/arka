package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

// upstreamRow is strictly internal to the postgres package for JSONB marshaling.
type upstreamRow struct {
	StreamingDownloadEnabled bool   `json:"streamingDownloadEnabled,omitempty"`
	ProxyURL                 string `json:"proxyUrl,omitempty"`
	ProxyUsername            string `json:"proxyUsername,omitempty"`
	ProxyPassword            string `json:"proxyPassword,omitempty"`
	URL                      string `json:"url"`
	Username                 string `json:"username,omitempty"`
	Password                 string `json:"password,omitempty"`
	BearerToken              string `json:"bearerToken,omitempty"`
	CacheTTLSeconds          int    `json:"cacheTtlSeconds,omitempty"`
	MetadataCacheTTLSec      int    `json:"metadataCacheTtlSeconds,omitempty"`
	NegativeCacheTTLSec      int    `json:"negativeCacheTtlSeconds,omitempty"`
	PullThroughPersist       bool   `json:"pullThroughPersist,omitempty"`
}

func (s *Store) encodeUpstream(id domain.RepoID, u *domain.UpstreamConfig) ([]byte, error) {
	if u == nil {
		return nil, nil
	}
	b, err := json.Marshal(upstreamRow{
		StreamingDownloadEnabled: u.StreamingDownloadEnabled,
		URL:                      u.URL,
		ProxyURL:                 u.ProxyURL,
		ProxyUsername:            u.ProxyUsername,
		ProxyPassword:            u.ProxyPassword,
		Username:                 u.Username,
		Password:                 u.Password,
		BearerToken:              u.BearerToken,
		CacheTTLSeconds:          u.CacheTTLSeconds,
		MetadataCacheTTLSec:      u.MetadataCacheTTLSec,
		NegativeCacheTTLSec:      u.NegativeCacheTTLSec,
		PullThroughPersist:       u.PullThroughPersist,
	})
	if err != nil {
		return nil, err
	}
	return []byte(s.seal(repositoryConfig, id.String(), string(b))), nil
}

func (s *Store) decodeUpstream(id domain.RepoID, raw []byte) (*domain.UpstreamConfig, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	raw, err := s.revealJSON(repositoryConfig, id.String(), raw)
	if err != nil {
		return nil, err
	}
	var r upstreamRow
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &domain.UpstreamConfig{
		StreamingDownloadEnabled: r.StreamingDownloadEnabled,
		URL:                      r.URL,
		ProxyURL:                 r.ProxyURL,
		ProxyUsername:            r.ProxyUsername,
		ProxyPassword:            r.ProxyPassword,
		Username:                 r.Username,
		Password:                 r.Password,
		BearerToken:              r.BearerToken,
		CacheTTLSeconds:          r.CacheTTLSeconds,
		MetadataCacheTTLSec:      r.MetadataCacheTTLSec,
		NegativeCacheTTLSec:      r.NegativeCacheTTLSec,
		PullThroughPersist:       r.PullThroughPersist,
	}, nil
}

func (s *Store) CreateRepository(ctx context.Context, repo domain.Repository) (domain.Repository, error) {
	if repo.ID.IsZero() {
		repo.ID = domain.NewRepoID()
	}
	upstreamJSON, err := s.encodeUpstream(repo.ID, repo.Upstream)
	if err != nil {
		return domain.Repository{}, domain.Internal("encode upstream config", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Repository{}, domain.Internal("begin tx", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if repo.Type == domain.RepoTypeGroup && repo.MemberIDs != nil {
		if err := lockGroupTopology(ctx, tx); err != nil {
			return domain.Repository{}, err
		}
	}

	var out domain.Repository
	var rawUpstream []byte
	var repoType string
	err = tx.QueryRow(ctx, `
		INSERT INTO repositories (id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id,proxy_policy)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12, $13,$14,$15)
		RETURNING id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at
	`, repo.ID, repo.Name, repo.Format, string(repo.Type), repo.PoolID, repo.Description, repo.AnonymousRead, repo.Online, upstreamJSON, ensureJSON(repo.FormatConfig), repo.QuotaBytes, defaultQuotaWarn(repo.QuotaWarnPercent), repo.WritePolicy.Default(), repo.RoutingRuleID, repo.ProxyPolicy).Scan(
		&out.ID, &out.Name, &out.Format, &repoType, &out.PoolID, &out.Description,
		&out.AnonymousRead, &out.Online, &rawUpstream, &out.FormatConfig, &out.QuotaBytes, &out.QuotaWarnPercent, &out.WritePolicy, &out.RoutingRuleID, &out.ProxyPolicy, &out.CreatedAt, &out.UpdatedAt,
	)
	if isForeignKeyViolation(err) {
		return domain.Repository{}, domain.InvalidInput("unknown storage pool or routing rule")
	}
	if isUniqueViolation(err) {
		return domain.Repository{}, domain.Conflict("repository with this name already exists")
	}
	if err != nil {
		return domain.Repository{}, domain.Internal("insert repository", err)
	}
	out.Type = domain.RepoType(repoType)
	out.Upstream, err = s.decodeUpstream(out.ID, rawUpstream)
	if err != nil {
		return domain.Repository{}, domain.Internal("decode upstream", err)
	}

	if out.Type == domain.RepoTypeGroup && len(repo.MemberIDs) > 0 {
		for idx, memberID := range repo.MemberIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO group_members (group_id, member_id, position) VALUES ($1, $2, $3)
			`, out.ID, memberID, idx); err != nil {
				return domain.Repository{}, domain.InvalidInput("invalid group member repository")
			}
		}
		if err := validateGroupTopology(ctx, tx, out.ID); err != nil {
			return domain.Repository{}, err
		}
		out.MemberIDs = append([]domain.RepoID(nil), repo.MemberIDs...)
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Repository{}, domain.Internal("commit create repository", err)
	}
	return out, nil
}

func loadMembers(ctx context.Context, query func(context.Context, string, ...any) (pgx.Rows, error), groupID domain.RepoID) ([]domain.RepoID, error) {
	rows, err := query(ctx, `
		SELECT member_id FROM group_members WHERE group_id = $1 ORDER BY position ASC
	`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []domain.RepoID
	for rows.Next() {
		var id domain.RepoID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) scanRepository(ctx context.Context, row pgx.Row) (domain.Repository, error) {
	var out domain.Repository
	var rawUpstream []byte
	var repoType string
	err := row.Scan(
		&out.ID, &out.Name, &out.Format, &repoType, &out.PoolID, &out.Description,
		&out.AnonymousRead, &out.Online, &rawUpstream, &out.FormatConfig, &out.QuotaBytes, &out.QuotaWarnPercent, &out.WritePolicy, &out.RoutingRuleID, &out.ProxyPolicy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.Repository{}, domain.Internal("query repository", err)
	}
	out.Type = domain.RepoType(repoType)
	out.Upstream, err = s.decodeUpstream(out.ID, rawUpstream)
	if err != nil {
		return domain.Repository{}, domain.Internal("decode upstream", err)
	}
	if out.Type == domain.RepoTypeGroup {
		out.MemberIDs, err = loadMembers(ctx, s.readQueries(ctx).Query, out.ID)
		if err != nil {
			return domain.Repository{}, domain.Internal("load group members", err)
		}
	}
	return out, nil
}

func (s *Store) GetRepository(ctx context.Context, id domain.RepoID) (domain.Repository, error) {
	row := s.readQueries(ctx).QueryRow(ctx, `
		SELECT id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at
		FROM repositories WHERE id = $1
	`, id)
	return s.scanRepository(ctx, row)
}

func (s *Store) GetRepositoryByName(ctx context.Context, name string) (domain.Repository, error) {
	row := s.readQueries(ctx).QueryRow(ctx, `
		SELECT id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at
		FROM repositories WHERE name = $1
	`, name)
	return s.scanRepository(ctx, row)
}

const repositoryColumns = `id, name, format, repo_type, pool_id, description, anonymous_read, online,
	upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at`

func (s *Store) ListRepositories(ctx context.Context, formatFilter string, typeFilter string) ([]domain.Repository, error) {
	return s.listRepositoryDetails(ctx, "SELECT "+repositoryColumns+` FROM repositories
		WHERE ($1 = '' OR format = $1) AND ($2 = '' OR repo_type = $2) ORDER BY name`, formatFilter, typeFilter)
}

var _ spi.RepositoryDirectoryStore = (*Store)(nil)

func (s *Store) ListRepositoryDirectoryCandidates(ctx context.Context, f spi.RepositoryDirectoryFilters) ([]domain.Repository, error) {
	rows, err := s.readQueries(ctx).Query(ctx, `
		SELECT id, name, format, repo_type, anonymous_read, online, write_policy
		FROM repositories
		WHERE ($1 = '' OR format = $1)
		  AND ($2 = '' OR repo_type = $2)
		  AND ($3 = '' OR strpos(lower(name),lower($3)) > 0 OR strpos(lower(format),lower($3)) > 0
		       OR strpos(lower(repo_type),lower($3)) > 0 OR strpos(lower(description),lower($3)) > 0)
		  AND ($4 = '' OR ($4 = 'public' AND anonymous_read) OR ($4 = 'private' AND NOT anonymous_read))
		  AND ($5::uuid[] IS NULL OR id=ANY($5))
		ORDER BY name`, f.Format, f.Type, f.Query, f.Access, f.IDs)
	if err != nil {
		return nil, domain.Internal("list repository directory candidates", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Repository, error) {
		var r domain.Repository
		err := row.Scan(&r.ID, &r.Name, &r.Format, &r.Type, &r.AnonymousRead, &r.Online, &r.WritePolicy)
		return r, err
	})
}

func (s *Store) ListRepositoryDirectoryDetails(ctx context.Context, ids []domain.RepoID) ([]domain.Repository, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.listRepositoryDetails(ctx, "SELECT "+repositoryColumns+` FROM repositories
		JOIN unnest($1::uuid[]) WITH ORDINALITY AS page(repo_id, ordinal) ON id=page.repo_id ORDER BY page.ordinal`, ids)
}

// ReadRepositoryGraph loads the reachable nodes and their ordered memberships
// with two set-based reads. The group resolver supplies the read snapshot.
func (s *Store) ReadRepositoryGraph(ctx context.Context, root domain.RepoID) ([]domain.Repository, error) {
	return s.listRepositoryDetails(ctx, `
		WITH RECURSIVE graph(repo_id) AS (
			SELECT id FROM repositories WHERE id=$1
			UNION SELECT m.member_id FROM group_members m JOIN graph g ON g.repo_id=m.group_id
		)
		SELECT `+repositoryColumns+` FROM repositories JOIN graph ON graph.repo_id=repositories.id`, root)
}

func (s *Store) listRepositoryDetails(ctx context.Context, query string, args ...any) ([]domain.Repository, error) {
	rows, err := s.readQueries(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, domain.Internal("list repositories", err)
	}
	defer rows.Close()

	var repos []domain.Repository
	for rows.Next() {
		var r domain.Repository
		var rawUpstream []byte
		var repoType string
		if err := rows.Scan(
			&r.ID, &r.Name, &r.Format, &repoType, &r.PoolID, &r.Description,
			&r.AnonymousRead, &r.Online, &rawUpstream, &r.FormatConfig, &r.QuotaBytes, &r.QuotaWarnPercent, &r.WritePolicy, &r.RoutingRuleID, &r.ProxyPolicy, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, domain.Internal("scan repository", err)
		}
		r.Type = domain.RepoType(repoType)
		r.Upstream, err = s.decodeUpstream(r.ID, rawUpstream)
		if err != nil {
			return nil, domain.Internal("decode upstream", err)
		}
		repos = append(repos, r)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate repositories", err)
	}
	groupIDs := make([]domain.RepoID, 0)
	groups := make(map[domain.RepoID]*domain.Repository)
	for i := range repos {
		if repos[i].Type == domain.RepoTypeGroup {
			groupIDs = append(groupIDs, repos[i].ID)
			groups[repos[i].ID] = &repos[i]
		}
	}
	if len(groupIDs) > 0 {
		members, err := s.readQueries(ctx).Query(ctx, `SELECT group_id,member_id FROM group_members
			WHERE group_id=ANY($1::uuid[]) ORDER BY group_id,position`, groupIDs)
		if err != nil {
			return nil, domain.Internal("load group memberships", err)
		}
		defer members.Close()
		for members.Next() {
			var group, member domain.RepoID
			if err := members.Scan(&group, &member); err != nil {
				return nil, err
			}
			groups[group].MemberIDs = append(groups[group].MemberIDs, member)
		}
		if err := members.Err(); err != nil {
			return nil, err
		}
	}
	return repos, nil
}

func (s *Store) UpdateRepository(ctx context.Context, repo domain.Repository) (domain.Repository, error) {
	upstreamJSON, err := s.encodeUpstream(repo.ID, repo.Upstream)
	if err != nil {
		return domain.Repository{}, domain.Internal("encode upstream", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Repository{}, domain.Internal("begin update repo tx", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if repo.Type == domain.RepoTypeGroup && repo.MemberIDs != nil {
		if err := lockGroupTopology(ctx, tx); err != nil {
			return domain.Repository{}, err
		}
	}

	var out domain.Repository
	var rawUpstream []byte
	var repoType string
	var revision *time.Time
	if !repo.UpdatedAt.IsZero() {
		revision = &repo.UpdatedAt
	}
	err = tx.QueryRow(ctx, `
		UPDATE repositories
		SET description = $2,
		    anonymous_read = $3,
		    online = $4,
		    upstream_config = $5,
		    format_config = $6::jsonb,
		    quota_bytes = $7,
		    quota_warn_percent = $8,
		    write_policy = $9, routing_rule_id=$11, proxy_policy=$12,
		    updated_at = NOW()
		WHERE id = $1 AND ($10::timestamptz IS NULL OR updated_at = $10)
		RETURNING id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at
	`, repo.ID, repo.Description, repo.AnonymousRead, repo.Online, upstreamJSON, ensureJSON(repo.FormatConfig), repo.QuotaBytes, defaultQuotaWarn(repo.QuotaWarnPercent), repo.WritePolicy.Default(), revision, repo.RoutingRuleID, repo.ProxyPolicy).Scan(
		&out.ID, &out.Name, &out.Format, &repoType, &out.PoolID, &out.Description,
		&out.AnonymousRead, &out.Online, &rawUpstream, &out.FormatConfig, &out.QuotaBytes, &out.QuotaWarnPercent, &out.WritePolicy, &out.RoutingRuleID, &out.ProxyPolicy, &out.CreatedAt, &out.UpdatedAt,
	)
	if isForeignKeyViolation(err) {
		return domain.Repository{}, domain.InvalidInput("unknown routing rule")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if e := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM repositories WHERE id=$1)", repo.ID).Scan(&exists); e != nil {
			return domain.Repository{}, e
		}
		if exists {
			return domain.Repository{}, domain.Conflict("repository configuration changed during update")
		}
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.Repository{}, domain.Internal("update repository", err)
	}
	out.Type = domain.RepoType(repoType)
	out.Upstream, err = s.decodeUpstream(out.ID, rawUpstream)
	if err != nil {
		return domain.Repository{}, domain.Internal("decode upstream", err)
	}

	if out.Type == domain.RepoTypeGroup && repo.MemberIDs != nil {
		if _, err := tx.Exec(ctx, "DELETE FROM group_members WHERE group_id = $1", out.ID); err != nil {
			return domain.Repository{}, domain.Internal("clear group members", err)
		}
		for idx, memberID := range repo.MemberIDs {
			if _, err := tx.Exec(ctx, "INSERT INTO group_members (group_id, member_id, position) VALUES ($1, $2, $3)", out.ID, memberID, idx); err != nil {
				return domain.Repository{}, domain.InvalidInput("invalid group member repository")
			}
		}
		if err := validateGroupTopology(ctx, tx, out.ID); err != nil {
			return domain.Repository{}, err
		}
		out.MemberIDs = append([]domain.RepoID(nil), repo.MemberIDs...)
	} else if out.Type == domain.RepoTypeGroup {
		out.MemberIDs, err = loadMembers(ctx, tx.Query, out.ID)
		if err != nil {
			return domain.Repository{}, domain.Internal("load group members", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Repository{}, domain.Internal("commit update repository", err)
	}
	return out, nil
}

func (s *Store) PromoteRepositoryToHosted(ctx context.Context, id domain.RepoID) (domain.Repository, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE repositories
		SET repo_type = 'hosted', routing_rule_id=NULL,proxy_policy='{}',
		    upstream_config = NULL,
		    updated_at = NOW()
		WHERE id = $1 AND repo_type = 'proxy'
		RETURNING id, name, format, repo_type, pool_id, description, anonymous_read, online, upstream_config, format_config, quota_bytes, quota_warn_percent, write_policy, routing_rule_id, proxy_policy, created_at, updated_at
	`, id)
	out, err := s.scanRepository(ctx, row)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Repository{}, domain.InvalidState("repository not found or is not a proxy repository")
		}
		return domain.Repository{}, err
	}
	return out, nil
}

func (s *Store) DeleteRepository(ctx context.Context, id domain.RepoID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM repositories WHERE id = $1", id)
	if isForeignKeyViolation(err) {
		return domain.Conflict("repository is still referenced by a group or recovery records")
	}
	if err != nil {
		return domain.Internal("delete repository", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("repository not found")
	}
	return nil
}

func defaultQuotaWarn(percent int) int {
	if percent == 0 {
		return 80
	}
	return percent
}

// SortRepositoryDirectory uses the accounting counters already maintained on
// repositories. Usage values that the principal cannot read sort as zero.
func (s *Store) SortRepositoryDirectory(ctx context.Context, visible, readableUsage []domain.RepoID, sort string, descending bool, limit, offset int) ([]domain.RepoID, error) {
	var order string
	switch sort {
	case "assets":
		order = "coalesce(usage.asset_count,0)"
	case "size":
		order = "coalesce(usage.used_bytes,0)"
	case "quota":
		order = `CASE WHEN r.quota_bytes <= 0 THEN -1
			ELSE 100 * coalesce(usage.used_bytes,0)::double precision / r.quota_bytes END`
	default:
		return nil, domain.InvalidInput("invalid repository directory sort")
	}
	if descending {
		order += " DESC"
	}
	rows, err := s.readQueries(ctx).Query(ctx, `WITH usage AS MATERIALIZED (
		SELECT id, asset_count, used_bytes FROM repositories WHERE id=ANY($2::uuid[])
	) SELECT r.id FROM repositories r LEFT JOIN usage ON usage.id=r.id
		WHERE r.id=ANY($1::uuid[]) ORDER BY `+order+",r.name LIMIT $3 OFFSET $4",
		visible, readableUsage, limit, offset)
	if err != nil {
		return nil, domain.Internal("sort repository directory", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[domain.RepoID])
}

// Acquire locks in stable order. Recheck usage under the same row lock
// taken by asset publication, including writes since the review screen.
func (s *Store) SetRepositoryQuotas(ctx context.Context, change domain.RepositoryQuotas) error {
	targets := slices.Clone(change.Targets)
	slices.SortFunc(targets, func(a, b domain.RepositoryQuotaTarget) int {
		return strings.Compare(a.RepoID.String(), b.RepoID.String())
	})
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, target := range targets {
			tag, err := tx.Exec(ctx, `UPDATE repositories SET quota_bytes=$3,quota_warn_percent=$4,
 updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE id=$1 AND updated_at=$2 AND repo_type<>'group' AND ($3::bigint=0 OR used_bytes<=$3)`, target.RepoID, target.ExpectedUpdatedAt, change.Bytes, change.WarnPercent)
			if err != nil {
				return domain.Internal("set repository quotas", err)
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("repository changed, is a group or exceeds the new quota; reload and review the batch")
			}
		}
		return nil
	})
}
