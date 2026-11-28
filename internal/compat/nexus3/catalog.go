package nexus3

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const pageSize = 50

func (a *adapter) components(w http.ResponseWriter, r *http.Request, _ string) error {
	return a.list(w, r, true, true)
}
func (a *adapter) search(w http.ResponseWriter, r *http.Request, _ string) error {
	return a.list(w, r, true, false)
}
func (a *adapter) assets(w http.ResponseWriter, r *http.Request, _ string) error {
	return a.list(w, r, false, true)
}
func (a *adapter) searchAssets(w http.ResponseWriter, r *http.Request, _ string) error {
	return a.list(w, r, false, false)
}

func (a *adapter) list(w http.ResponseWriter, r *http.Request, components, listOnly bool) error {
	items, token, err := a.readPage(r, components, listOnly, pageSize)
	if err != nil {
		return err
	}
	if components {
		out := page[component]{Items: make([]component, 0, len(items)), ContinuationToken: token}
		for _, item := range items {
			out.Items = append(out.Items, a.mapComponent(item.Assets))
		}
		writeJSON(w, out)
	} else {
		out := page[asset]{Items: make([]asset, 0, len(items)), ContinuationToken: token}
		for _, item := range items {
			out.Items = append(out.Items, a.mapAsset(item.Assets[0]))
		}
		writeJSON(w, out)
	}
	return nil
}

func (a *adapter) readPage(r *http.Request, components, listOnly bool, limit int) ([]core.CatalogItem, *string, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, nil, domain.InvalidInput("invalid search query")
	}
	q, match, err := parseCatalogQuery(values, components, listOnly)
	if err != nil {
		return nil, nil, err
	}
	token := values.Get("continuationToken")
	values.Del("continuationToken")
	actor := auth.PrincipalFrom(r.Context())
	binding := actor.UserID.String() + "\x00" + r.URL.Path + "\x00" + values.Encode()
	if token != "" {
		q.After, err = a.decodeCursor(token, binding)
		if err != nil {
			return nil, nil, err
		}
	}
	items, err := a.kernel.ReadArtifactCatalog(r.Context(), actor, q, limit+1, match)
	if domain.IsCode(err, domain.ErrCodeNotFound) && !listOnly {
		return []core.CatalogItem{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(items) > limit {
		next := a.encodeCursor(items[limit-1].Cursor, binding)
		return items[:limit], &next, nil
	}
	return items, nil, nil
}

func (a *adapter) download(w http.ResponseWriter, r *http.Request, _ string) error {
	if r.URL.Query().Has("continuationToken") {
		return domain.InvalidInput("download does not accept a continuation token")
	}
	items, next, err := a.readPage(r, false, false, 1)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return domain.NotFound("no matching asset")
	}
	if next != nil && r.URL.Query().Get("sort") == "" {
		return domain.InvalidInput("multiple assets match the download query")
	}
	hit := items[0].Assets[0]
	if err := a.kernel.AuthorizeCatalogDownload(r.Context(), hit); err != nil {
		return err
	}
	w.Header().Set("Location", a.mapAsset(hit).DownloadURL)
	w.WriteHeader(http.StatusFound)
	return nil
}

func (a *adapter) asset(w http.ResponseWriter, r *http.Request, id string) error {
	return a.get(w, r, id, false)
}
func (a *adapter) component(w http.ResponseWriter, r *http.Request, id string) error {
	return a.get(w, r, id, true)
}
func (a *adapter) get(w http.ResponseWriter, r *http.Request, id string, components bool) error {
	repo, selection, err := parseContentID(id, components)
	if err != nil {
		return err
	}
	items, err := a.kernel.ReadArtifactCatalog(r.Context(), auth.PrincipalFrom(r.Context()), spi.CatalogQuery{
		RepoID: repo, Selection: selection, Components: components, Sort: "repository",
	}, 1, nil)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return domain.NotFound("content not found")
	}
	if components {
		writeJSON(w, a.mapComponent(items[0].Assets))
	} else {
		writeJSON(w, a.mapAsset(items[0].Assets[0]))
	}
	return nil
}

func (a *adapter) deleteAsset(w http.ResponseWriter, r *http.Request, id string) error {
	return a.delete(w, r, id, false)
}
func (a *adapter) deleteComponent(w http.ResponseWriter, r *http.Request, id string) error {
	return a.delete(w, r, id, true)
}
func (a *adapter) delete(w http.ResponseWriter, r *http.Request, id string, component bool) error {
	repo, selection, err := parseContentID(id, component)
	if err != nil {
		return err
	}
	if err := a.kernel.DeleteCatalogAsset(r.Context(), auth.PrincipalFrom(r.Context()), repo, selection, component); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func parseCatalogQuery(v url.Values, components, listOnly bool) (spi.CatalogQuery, func(spi.CatalogAsset) bool, error) {
	q := spi.CatalogQuery{Repository: v.Get("repository"), Format: coreFormat(v.Get("format")), Components: components, Sort: v.Get("sort")}
	for key, values := range v {
		if len(values) != 1 || len(values[0]) > 4096 || strings.ContainsRune(values[0], 0) {
			return q, nil, domain.InvalidInput("invalid search parameter")
		}
		switch key {
		case "repository", "continuationToken":
			continue
		case "q", "format", "group", "name", "version", "sha256", "sha1", "md5", "sha512", "sort", "direction",
			"maven.groupId", "maven.artifactId", "maven.baseVersion", "maven.extension", "maven.classifier":
			if !listOnly {
				continue
			}
		}
		return q, nil, domain.InvalidInput("unsupported search parameter: " + key)
	}
	if listOnly && q.Repository == "" {
		return q, nil, repositoryRequired()
	}
	if q.Sort == "" {
		q.Sort = "path"
		if components {
			q.Sort = "name"
		}
	}
	switch q.Sort {
	case "repository", "name", "group", "version":
	case "path":
		if components {
			return q, nil, domain.InvalidInput("component sort does not support path")
		}
	default:
		return q, nil, domain.InvalidInput("unsupported search sort")
	}
	switch v.Get("direction") {
	case "", "asc":
		q.Descending = v.Get("direction") == "" && q.Sort == "version"
	case "desc":
		q.Descending = true
	default:
		return q, nil, domain.InvalidInput("unsupported search direction")
	}
	q.Query = v.Get("q")
	q.SHA512 = strings.ToLower(v.Get("sha512"))
	q.Namespace, q.Name, q.Version = v.Get("group"), v.Get("name"), v.Get("version")
	q.SHA256, q.SHA1, q.MD5 = strings.ToLower(v.Get("sha256")), strings.ToLower(v.Get("sha1")), strings.ToLower(v.Get("md5"))
	for _, alias := range []struct {
		key   string
		value *string
	}{
		{"maven.groupId", &q.Namespace}, {"maven.artifactId", &q.Name}, {"maven.baseVersion", &q.Version},
	} {
		if s := v.Get(alias.key); s != "" {
			if *alias.value != "" && *alias.value != s {
				return q, nil, domain.InvalidInput("conflicting coordinate parameters")
			}
			*alias.value = s
		}
	}
	for key := range v {
		if strings.HasPrefix(key, "maven.") {
			if q.Format != "" && q.Format != "maven" {
				return q, nil, domain.InvalidInput("Maven search parameters require a Maven repository")
			}
			q.Format = "maven"
		}
	}
	if q.Format == "" && (strings.HasPrefix(q.Name, "/") || strings.HasPrefix(q.Namespace, "/")) {
		q.Format = "raw"
	}
	if q.Format == "raw" {
		q.Namespace = strings.Trim(q.Namespace, "/")
		if strings.HasPrefix(q.Name, "/") {
			q.PathExact = strings.TrimLeft(q.Name, "/")
			q.Name = ""
		}
	}
	extension := v.Get("maven.extension")
	if extension != "" {
		if !validPart(extension) {
			return q, nil, domain.InvalidInput("invalid Maven extension")
		}
		q.PathSuffix = "." + extension
	}
	var match func(spi.CatalogAsset) bool
	if v.Has("maven.classifier") {
		classifier := v.Get("maven.classifier")
		if classifier != "" && !validPart(classifier) {
			return q, nil, domain.InvalidInput("invalid Maven classifier")
		}
		match = func(hit spi.CatalogAsset) bool {
			return matchesMavenClassifier(hit, classifier, extension)
		}
	}
	return q, match, nil
}

func matchesMavenClassifier(hit spi.CatalogAsset, classifier, extension string) bool {
	if hit.ArtifactID == nil {
		return false
	}
	file := path.Base(hit.Asset.Path)
	if extension == "" {
		extension = strings.TrimPrefix(path.Ext(file), ".")
	}
	stem, ok := strings.CutSuffix(file, "."+extension)
	if !ok {
		return false
	}
	suffix, ok := strings.CutPrefix(stem, hit.Name+"-"+hit.Version)
	if !ok && strings.HasSuffix(hit.Version, "-SNAPSHOT") {
		suffix, ok = timestampedMavenVariant(stem, hit.Name+"-"+strings.TrimSuffix(hit.Version, "SNAPSHOT"))
	}
	return ok && (classifier == "" && suffix == "" || classifier != "" && suffix == "-"+classifier)
}
