package postgres

import (
	"context"
	"fmt"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Order common numeric versions naturally. The qualifier and raw version are
// stable tie-breakers for equivalent spellings and non-numeric versions.
const catalogVersionOrder = `CASE WHEN c.version ~ '^[0-9]+(\.[0-9]+)*([+-].+)?$' THEN
	'1' || (
		SELECT string_agg(lpad(length(part)::text, 6, '0') || part, '.' ORDER BY ord)
		FROM (
			SELECT coalesce(nullif(ltrim(segment,'0'),''),'0') AS part, ord
			FROM unnest(string_to_array(regexp_replace(split_part(split_part(c.version,'+',1),'-',1),'(\.0+)+$',''),'.'))
			WITH ORDINALITY AS t(segment,ord)
		) AS numeric_segments
	) || CASE WHEN split_part(c.version,'+',1) LIKE '%-%'
		THEN '!0' || lower(substring(split_part(c.version,'+',1) FROM '-(.*)'))
		ELSE '!1' END
	ELSE '0' || coalesce(c.version,'') END`

var _ spi.ArtifactCatalogStore = (*Store)(nil)

func (s *Store) WalkArtifactCatalog(ctx context.Context, repos []domain.RepoID, q spi.CatalogQuery, visit func(spi.CatalogAsset) bool) error {
	if len(repos) == 0 {
		return nil
	}
	key := "a.id"
	if q.Components {
		key = "COALESCE(c.id,a.id)"
	}
	name := "COALESCE(c.name,a.path)"
	group := "COALESCE(c.namespace,'')"
	version := "COALESCE(c.version,'')"
	order := map[string]string{
		"repository": "r.name", "name": name, "group": group, "version": catalogVersionOrder, "path": "a.path",
	}[q.Sort]
	if order == "" {
		return domain.InvalidInput("invalid catalog sort")
	}
	order += ` COLLATE "C"`
	repo := `r.name COLLATE "C"`
	direction, compare := " ASC", ">"
	if q.Descending {
		direction, compare = " DESC", "<"
	}
	args := []any{repos}
	where := " WHERE a.repo_id = ANY($1::uuid[])"
	add := func(expr string, value any) {
		args = append(args, value)
		where += " AND " + fmt.Sprintf(expr, len(args))
	}
	if !q.Selection.AssetID.IsZero() {
		add("a.id = $%d", q.Selection.AssetID)
		if q.Selection.Standalone {
			where += " AND a.artifact_id IS NULL"
		}
	}
	if !q.Selection.ArtifactID.IsZero() {
		add("a.artifact_id = $%d", q.Selection.ArtifactID)
	}
	for _, filter := range []struct{ expr, value string }{
		{name + " = $%d", q.Name}, {group + " = $%d", q.Namespace}, {version + " = $%d", q.Version},
		{"a.sha256 = $%d", q.SHA256}, {"a.sha1 = $%d", q.SHA1}, {"a.md5 = $%d", q.MD5}, {"a.sha512 = $%d", q.SHA512},
		{"a.path = $%d", q.PathExact}, {"a.path LIKE $%d", q.PathSuffix},
	} {
		if filter.value != "" {
			value := filter.value
			if filter.expr == "a.path LIKE $%d" {
				value = "%" + treeLikeEscape.Replace(value)
			}
			add(filter.expr, value)
		}
	}
	if q.Query != "" {
		add("concat("+name+", ' ', "+group+", ' ', "+version+", ' ', a.path) ILIKE $%d", "%"+treeLikeEscape.Replace(q.Query)+"%")
	}
	if q.After.ID != "" {
		i := len(args)
		where += fmt.Sprintf(" AND (%s,%s,%s) %s ($%d,$%d,$%d::uuid)", order, repo, key, compare, i+1, i+2, i+3)
		args = append(args, q.After.Value, q.After.Repository, q.After.ID)
	}
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+searchColumns+",c.id,"+order+","+key+`::text
		FROM assets a JOIN repositories r ON r.id=a.repo_id LEFT JOIN artifacts c ON c.id=a.artifact_id AND c.repo_id=a.repo_id`+
		where+" ORDER BY "+order+direction+","+repo+direction+","+key+direction+",a.path", args...)
	if err != nil {
		return domain.Internal("query artifact catalog", err)
	}
	defer rows.Close()
	for rows.Next() {
		var hit spi.CatalogAsset
		if err := rows.Scan(append(matchDest(&hit.AssetSearchMatch), &hit.ArtifactID, &hit.Cursor.Value, &hit.Cursor.ID)...); err != nil {
			return domain.Internal("read artifact catalog", err)
		}
		hit.Repository.ID = hit.Asset.RepoID
		hit.Cursor.Repository = hit.Repository.Name
		if !visit(hit) {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return domain.Internal("iterate artifact catalog", err)
	}
	return nil
}
