package protocol

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/htmlview"
	"github.com/ccsert/arka/internal/spi"
)

//go:embed index.html
var indexSource string
var indexTemplate = template.Must(template.New("index").Parse(indexSource))

type indexLink struct{ Name, URL string }
type indexEntry struct {
	indexLink
	Size                     int64
	Directory                bool
	Updated, Preview, Source string
	OtherSources             int
}
type indexData struct {
	Chinese, Proxy, Group, Merged                 bool
	Repo, Prefix, Parent, Next, First, ReportName string
	Total                                         int64
	Members                                       []indexLink
	Crumbs                                        []indexLink
	Rows                                          []indexEntry
	Report                                        template.HTML
}

func indexPath(repo, prefix string) string {
	u := url.URL{Path: "/browse/" + repo + "/" + prefix}
	return u.EscapedPath()
}

// ServeIndex is an independent read-only data plane. Never intercept a package
// client's directory or negotiate a different response on /repository/.
func (rt *Router) ServeIndex(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := rt.index(r)
	if err != nil {
		status := http.StatusInternalServerError
		if e, ok := domain.AsError(err); ok {
			status = e.Status
		}
		if status == http.StatusUnauthorized {
			h.Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	var buf bytes.Buffer
	if err := indexTemplate.Execute(&buf, data); err != nil {
		http.Error(w, "index unavailable", http.StatusInternalServerError)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	if r.Method != http.MethodHead {
		_, _ = buf.WriteTo(w)
	}
}

func (rt *Router) index(r *http.Request) (indexData, error) {
	var out indexData
	name, prefix, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/browse/"), "/")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || name == "" || len(prefix) > 8192 || strings.Count(prefix, "/") > 256 || !auth.ValidResourcePath(prefix) || strings.HasPrefix(prefix, "/") || strings.Contains(prefix, "//") {
		return out, domain.InvalidInput("invalid directory")
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	ctx := r.Context()
	repo, err := rt.kernel.Store().GetRepositoryByName(ctx, name)
	if err != nil {
		return out, err
	}
	out.Repo, out.Prefix = repo.Name, prefix
	out.Chinese = strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "zh")
	base := indexPath(repo.Name, "")
	out.Crumbs = []indexLink{{repo.Name + "/", base}}
	cur := ""
	for _, part := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if part == "" {
			continue
		}
		out.Parent = indexPath(repo.Name, cur)
		cur += part + "/"
		out.Crumbs = append(out.Crumbs, indexLink{part + "/", indexPath(repo.Name, cur)})
	}
	here := indexPath(repo.Name, prefix)
	if file := q.Get("report"); file != "" {
		if strings.Contains(file, "/") {
			return out, domain.InvalidInput("invalid filename")
		}
		report, err := htmlview.Read(ctx, rt.kernel, repo, prefix+file, r.Method == http.MethodGet)
		if err != nil {
			return out, err
		}
		out.ReportName, out.Report = file, report.Fragment
		return out, nil
	}
	limit := 100
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			return out, domain.InvalidInput("invalid limit")
		}
	}
	var tree core.RepositoryTree
	out.Group = repo.Type == domain.RepoTypeGroup
	if out.Group {
		group, err := rt.kernel.BrowseGroupTree(ctx, auth.PrincipalFrom(ctx), repo.ID, prefix, limit, q.Get("cursor"))
		if err != nil {
			return out, err
		}
		for _, member := range group.Members {
			out.Members = append(out.Members, indexLink{member.Name, indexPath(member.Name, prefix)})
		}
		if !group.Merged {
			return out, nil
		}
		tree = group.RepositoryTree
		out.Merged, out.Proxy = true, group.HasProxy
	} else {
		tree, err = rt.kernel.BrowseRepositoryTree(ctx, auth.PrincipalFrom(ctx), repo.ID, prefix, limit, q.Get("cursor"))
		if err != nil {
			return out, err
		}
		out.Proxy = tree.Repository.Type == domain.RepoTypeProxy
	}
	repo = tree.Repository
	out.Total = tree.Page.TotalEntries
	if q.Has("cursor") {
		out.First = here + "?limit=" + strconv.Itoa(limit)
	}
	if tree.Page.HasMore {
		out.Next = here + "?limit=" + strconv.Itoa(limit) + "&cursor=" + url.QueryEscape(tree.Page.NextCursor)
	}
	preview := htmlview.Supported(rt.kernel, repo)
	var coordinates map[domain.ArtifactID]domain.Artifact
	if registry := rt.kernel.Formats(); registry != nil {
		d, _ := registry.Get(repo.Format)
		if native, ok := d.(spi.AssetDownloadPathProvider); ok {
			var ids []domain.ArtifactID
			for _, entry := range tree.Page.Entries {
				a := entry.Asset
				if a.ArtifactID != nil && native.AssetDownloadPath(repo, a, nil) == "" {
					ids = append(ids, *a.ArtifactID)
				}
			}
			if len(ids) > 0 {
				coordinates, err = rt.kernel.Store().TreeCoordinates(ctx, repo.ID, ids)
				if err != nil {
					return out, err
				}
			}
		}
	}
	for _, entry := range tree.Page.Entries {
		var row indexEntry
		if dir, ok := strings.CutPrefix(entry.Key, "d:"); ok {
			row.Directory = true
			row.Name = dir + "/"
			row.URL = indexPath(repo.Name, prefix+row.Name)
			row.Size = entry.ItemCount
		} else {
			a := entry.Asset
			row.Name = strings.TrimPrefix(a.Path, prefix)
			row.Size = a.SizeBytes
			row.Source, row.OtherSources = entry.Source, entry.OtherSources
			row.Updated = a.UpdatedAt.UTC().Format("2006-01-02 15:04")
			var art *domain.Artifact
			if a.ArtifactID != nil {
				if coord, ok := coordinates[*a.ArtifactID]; ok {
					art = &coord
				}
			}
			row.URL = rt.kernel.AssetDownloadPath(repo, a, art)
			if preview && htmlview.IsReport(row.Name) && a.SizeBytes <= htmlview.MaxBytes {
				row.Preview = here + "?report=" + url.QueryEscape(row.Name)
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}
