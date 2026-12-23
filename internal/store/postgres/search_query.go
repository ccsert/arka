package postgres

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Only matching keys feed sorting and counting for broad filters. All three
// branches carry their sort keys and are disjoint, even when a term matches
// both a path and its coordinate or repository name.
const searchKeys = "a.id,a.repo_id,a.path,r.name AS repo_name"
const searchBase = " FROM assets a JOIN visible r ON r.id=a.repo_id"
const coordinateJoin = "JOIN artifacts c ON c.id=a.artifact_id AND c.repo_id=a.repo_id"
const coordinateText = "(lower(c.namespace) || chr(31) || lower(c.name) || chr(31) || lower(c.version))"
const catalogColumns = "id,name,format,repo_type,anonymous_read,asset_count"

type assetSearchSQL struct {
	args       []any
	with       string // defines visible repositories (and, for members, the policy summary)
	needsScope string
	filters    spi.AssetSearchFilters
	source     string
	pathFilter string
}

func (q *assetSearchSQL) arg(v any) string {
	q.args = append(q.args, v)
	return fmt.Sprintf("$%d", len(q.args))
}

func searchByRepository(ids []domain.RepoID, filters spi.AssetSearchFilters) assetSearchSQL {
	q := assetSearchSQL{filters: filters, needsScope: "false"}
	q.with = "WITH visible AS NOT MATERIALIZED (SELECT " + catalogColumns + " FROM repositories WHERE online AND id=ANY(" + q.arg(ids) + "::uuid[]))"
	return q
}

func catalogSearch(actor domain.Principal, format, repository string, filters spi.AssetSearchFilters) assetSearchSQL {
	q := assetSearchSQL{filters: filters, needsScope: "false"}
	targets := "SELECT " + catalogColumns + " FROM repositories WHERE online"
	if format != "" {
		targets += " AND format=" + q.arg(format)
	}
	if repository != "" {
		name := q.arg(repository)
		if id, err := domain.ParseRepoID(repository); err == nil {
			targets += " AND (name=" + name + " OR id=" + q.arg(id) + ")"
		} else {
			targets += " AND name=" + name
		}
	}
	switch {
	case actor.Authenticated && actor.Role == domain.RoleAdmin:
		q.with = "WITH visible AS NOT MATERIALIZED (" + targets + ")"
	case !actor.Authenticated || actor.UserID.IsZero():
		q.with = "WITH visible AS NOT MATERIALIZED (" + targets + " AND anonymous_read)"
	default:
		// An unscoped read/write/admin grant covers the whole repository.
		// If any selected private repository has only scoped grants, emit
		// just a marker; the kernel evaluates paths and coordinates itself.
		user := q.arg(actor.UserID)
		q.with = "WITH targets AS (" + targets + `), grants AS (
			SELECT repo_id,bool_or(path_prefix='' AND selector_id IS NULL) AS whole FROM repository_grants
			WHERE repo_id IN (SELECT id FROM targets) AND permission IN ('read','write','admin')
			AND ` + effectiveGrantSubject(user) + ` GROUP BY repo_id
		), policy AS (SELECT EXISTS(SELECT FROM targets r JOIN grants g ON g.repo_id=r.id
			WHERE NOT r.anonymous_read AND NOT g.whole) AS scoped),
		visible AS NOT MATERIALIZED (SELECT r.* FROM targets r LEFT JOIN grants g ON g.repo_id=r.id
			WHERE (r.anonymous_read OR g.whole) AND NOT (SELECT scoped FROM policy))`
		q.needsScope = "(SELECT scoped FROM policy)"
	}
	return q
}

func exactSearch(f spi.AssetSearchFilters) bool {
	return f.SHA256 != "" || f.SHA1 != "" || f.MD5 != "" || (f.Namespace != "" && f.Name != "" && f.Version != "")
}

func textOnly(f spi.AssetSearchFilters) bool {
	return f.Query != "" && f.Namespace == "" && f.Name == "" && f.Version == "" &&
		f.SHA256 == "" && f.SHA1 == "" && f.MD5 == "" && len(f.Properties) == 0
}

func coordinateContains(p string) string {
	return "(lower(c.namespace) LIKE " + p + " OR lower(c.name) LIKE " + p + " OR lower(c.version) LIKE " + p + ")"
}

func (q *assetSearchSQL) base() string {
	if q.source == "" {
		return searchBase
	}
	return " FROM " + q.source + " a JOIN visible r ON r.id=a.repo_id"
}

func (q *assetSearchSQL) restrictPaths(scopes []spi.AssetSearchScope) {
	var unrestricted []domain.RepoID
	var branches []string
	for _, scope := range scopes {
		if len(scope.Paths) == 0 {
			unrestricted = append(unrestricted, scope.Repository)
			continue
		}
		var rules []string
		for _, grant := range scope.Paths {
			var conditions []string
			if grant.Selector != nil {
				conditions = append(conditions, q.pathRule(*grant.Selector))
			}
			if len(grant.Prefixes) > 0 {
				prefixes := make([]string, 0, len(grant.Prefixes))
				for _, rule := range grant.Prefixes {
					prefixes = append(prefixes, q.pathRule(rule))
				}
				conditions = append(conditions, "("+strings.Join(prefixes, " OR ")+")")
			}
			if len(conditions) == 0 {
				conditions = append(conditions, "true")
			}
			rules = append(rules, "("+strings.Join(conditions, " AND ")+")")
		}
		branches = append(branches, "(a.repo_id="+q.arg(scope.Repository)+" AND ("+strings.Join(rules, " OR ")+"))")
	}
	if len(branches) == 0 {
		return
	}
	if len(unrestricted) > 0 {
		branches = append(branches, "a.repo_id=ANY("+q.arg(unrestricted)+"::uuid[])")
	}
	q.pathFilter = "(" + strings.Join(branches, " OR ") + ")"
}

func (q *assetSearchSQL) pathRule(rule spi.AssetSearchPathRule) string {
	value := rule.Value
	if rule.DotStyle {
		path := "ltrim(a.path,'/')"
		if rule.Canonical {
			path = "'/' || " + path
		}
		path = "replace(" + path + `,'.','/') COLLATE "C"`
		if rule.Exact {
			return path + "=" + q.arg(value)
		}
		return "starts_with(" + path + "," + q.arg(value) + ")"
	}
	if rule.Canonical {
		// Selector paths have exactly one leading slash after normalization.
		if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
			return "false"
		}
		value = value[1:]
	}
	if value == "" {
		if rule.Exact {
			return `(a.path COLLATE "C"='' OR (` + q.indexedPathPrefix("/") + ` AND ltrim(a.path,'/') COLLATE "C"=''))`
		}
		return "true"
	}

	// Most rows have zero or one leading slash. Legacy paths can have more;
	// scan only their slash range before applying the normalization.
	var plain, single, repeated string
	if rule.Exact {
		plain = q.indexedPathExact(value)
		single = q.indexedPathExact("/" + value)
		repeated = `ltrim(a.path,'/') COLLATE "C"=` + q.arg(value)
	} else {
		plain = q.indexedPathPrefix(value)
		single = q.indexedPathPrefix("/" + value)
		repeated = `starts_with(ltrim(a.path,'/') COLLATE "C",` + q.arg(value) + ")"
	}
	return "(" + plain + " OR " + single + " OR (" + q.indexedPathPrefix("//") + " AND " + repeated + "))"
}

func (q *assetSearchSQL) indexedPathExact(value string) string {
	return "(" + q.indexedPathPrefix(value) + ` AND a.path COLLATE "C"=` + q.arg(value) + ")"
}

func (q *assetSearchSQL) indexedPathPrefix(prefix string) string {
	// These comparisons use the existing text_pattern_ops B-tree without
	// depending on the database collation or a constant LIKE pattern.
	lower := "a.path ~>=~ " + q.arg(prefix)
	runes := []rune(prefix)
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == unicode.MaxRune {
			continue
		}
		runes[i]++
		if runes[i] == 0xD800 {
			runes[i] = 0xE000
		}
		return "(" + lower + " AND a.path ~<~ " + q.arg(string(runes[:i+1])) + ")"
	}
	return lower
}

func (q *assetSearchSQL) primaryPathGuard() string {
	var guards []string
	if q.filters.ExcludeEvidence {
		guards = append(guards, "a.role_override = ''")
	}
	for _, format := range slices.Sorted(maps.Keys(q.filters.PrimaryPathPrefixes)) {
		prefix := q.filters.PrimaryPathPrefixes[format]
		guards = append(guards, "(r.format<>"+q.arg(format)+" OR "+q.indexedPathPrefix(prefix)+")")
	}
	return strings.Join(guards, " AND ")
}

func (q *assetSearchSQL) direct(columns string) string {
	f := q.filters
	query := "SELECT " + columns + q.base() + " LEFT " + coordinateJoin
	var clauses []string
	if file := f.Files; file != nil {
		clauses = append(clauses, "a.repo_id="+q.arg(file.Repository))
		if len(file.Paths) > 0 {
			clauses = append(clauses, "a.path=ANY("+q.arg(file.Paths)+"::text[])")
		}
		if file.Contains != "" {
			clauses = append(clauses, "lower(a.path) LIKE lower("+q.arg("%"+treeLikeEscape.Replace(file.Contains)+"%")+")")
		}
		if file.Filename != "" {
			clauses = append(clauses, "(a.path="+q.arg(file.Filename)+" OR a.path LIKE "+q.arg("%/"+treeLikeEscape.Replace(file.Filename))+")")
		}
		var suffixes []string
		for _, suffix := range file.Suffixes {
			suffixes = append(suffixes, "lower(a.path) LIKE "+q.arg("%"+treeLikeEscape.Replace(strings.ToLower(suffix))))
		}
		clauses = append(clauses, "("+strings.Join(suffixes, " OR ")+")")
	}
	if guard := q.primaryPathGuard(); guard != "" {
		clauses = append(clauses, guard)
	}
	if q.pathFilter != "" {
		clauses = append(clauses, q.pathFilter)
	}
	for _, v := range []struct{ column, value string }{
		{"a.sha256", f.SHA256}, {"a.sha1", f.SHA1}, {"a.md5", f.MD5},
		{"c.namespace", f.Namespace}, {"c.name", f.Name}, {"c.version", f.Version},
	} {
		if v.value != "" {
			clauses = append(clauses, v.column+"="+q.arg(v.value))
		}
	}
	clauses = append(clauses, propertyPredicates(f.Properties, "asset_properties", "asset_id", "a.id", q.arg)...)
	if f.Query != "" {
		p := "lower(" + q.arg("%"+treeLikeEscape.Replace(f.Query)+"%") + ")"
		clauses = append(clauses, "(lower(a.path) LIKE "+p+" OR lower(r.name) LIKE "+p+" OR "+coordinateContains(p)+")")
	}
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	return query
}

func (q *assetSearchSQL) keys() string {
	if q.filters.Files != nil {
		return q.direct(searchKeys + ",a.updated_at")
	}
	if !textOnly(q.filters) {
		return q.direct(searchKeys)
	}
	p := "lower(" + q.arg("%"+treeLikeEscape.Replace(q.filters.Query)+"%") + ")"
	keys := "SELECT " + searchKeys + q.base()
	noPath := "lower(a.path) NOT LIKE " + p
	pathGuard := ""
	if guard := q.primaryPathGuard(); guard != "" {
		pathGuard = " AND " + guard
	}
	if q.pathFilter != "" {
		pathGuard += " AND " + q.pathFilter
	}
	return keys + " WHERE lower(a.path) LIKE " + p + pathGuard +
		" UNION ALL " + keys + " WHERE lower(r.name) LIKE " + p + " AND " + noPath + pathGuard +
		" UNION ALL " + keys + " " + coordinateJoin + " WHERE " + coordinateText + " LIKE " + p + " AND " + coordinateContains(p) +
		" AND lower(r.name) NOT LIKE " + p + " AND " + noPath + pathGuard
}

func (q *assetSearchSQL) fullPage(limit, offset int) string {
	pageBounds := " LIMIT " + q.arg(limit) + " OFFSET " + q.arg(offset)
	// A selective first page can carry its own exact total. The outer row
	// also conveys the policy decision when no assets were returned.
	if offset == 0 && exactSearch(q.filters) && !q.filters.VersionFirst {
		body := q.direct(searchColumns + ",count(*) OVER() AS total")
		return q.with + ", page AS (" + body + " ORDER BY r.name,a.path" + pageBounds +
			") SELECT page.*," + q.needsScope + " FROM (VALUES(1)) anchor LEFT JOIN page ON true ORDER BY page.repo_name,page.path"
	}
	keys := q.keys()
	hits := ", hits AS MATERIALIZED (" + keys + ")"
	total := "SELECT count(*) AS n FROM hits"
	if f := q.filters; f.Files == nil && f.Query == "" && f.Namespace == "" && f.Name == "" && f.Version == "" &&
		f.SHA256 == "" && f.SHA1 == "" && f.MD5 == "" && len(f.Properties) == 0 && !f.ExcludeEvidence && len(f.PrimaryPathPrefixes) == 0 {
		// Accounting triggers keep these counters on the asset snapshot.
		hits = ", hits AS NOT MATERIALIZED (" + keys + ")"
		total = "SELECT coalesce(sum(asset_count),0)::bigint AS n FROM visible"
	}
	pageKeys := "SELECT id FROM hits ORDER BY repo_name,path" + pageBounds
	pageOrder := "page.repo_name,page.path"
	if q.filters.Files != nil {
		pageKeys = "SELECT id FROM hits ORDER BY updated_at DESC,path" + pageBounds
		pageOrder = "page.updated_at DESC,page.path"
	}
	if q.filters.VersionFirst {
		pageKeys = "SELECT h.id,row_number() OVER(ORDER BY " + searchVersionOrder + ") AS position" + searchVersionSource + " ORDER BY position" + pageBounds
		pageOrder = "(SELECT k.position FROM page_keys k WHERE k.id=page.id)"
	}
	return q.with + hits + ", page_keys AS MATERIALIZED (" + pageKeys +
		"), page AS (SELECT " + searchColumns + " FROM page_keys k JOIN assets a ON a.id=k.id JOIN repositories r ON r.id=a.repo_id LEFT " + coordinateJoin +
		") SELECT page.*,totals.n," + q.needsScope + " FROM (" + total + ") totals LEFT JOIN page ON true ORDER BY " + pageOrder
}
