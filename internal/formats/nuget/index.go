package nuget

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type versionIndex struct {
	Versions []string `json:"versions"`
}
type catalogEntry struct {
	URL            string            `json:"@id"`
	ID             string            `json:"id"`
	Version        string            `json:"version"`
	Authors        string            `json:"authors"`
	Description    string            `json:"description"`
	Tags           textList          `json:"tags,omitempty"`
	ProjectURL     string            `json:"projectUrl,omitempty"`
	LicenseURL     string            `json:"licenseUrl,omitempty"`
	License        string            `json:"licenseExpression,omitempty"`
	Groups         []dependencyGroup `json:"dependencyGroups"`
	Listed         bool              `json:"listed"`
	PackageContent string            `json:"packageContent"`
	PackageTypes   []packageType     `json:"packageTypes,omitempty"`
}

// NuGet upstreams may serialize authors and tags as strings or arrays.
type textList []string

func (values *textList) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text != "" {
			*values = []string{text}
		}
		return nil
	}
	return json.Unmarshal(raw, (*[]string)(values))
}

func (entry *catalogEntry) UnmarshalJSON(raw []byte) error {
	type alias catalogEntry
	wire := struct {
		*alias
		Authors textList `json:"authors"`
		Tags    textList `json:"tags"`
		Listed  *bool    `json:"listed"`
	}{alias: (*alias)(entry)}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	entry.Authors, entry.Tags = strings.Join(wire.Authors, ", "), []string(wire.Tags)
	entry.Listed = wire.Listed == nil || *wire.Listed
	return nil
}

type registrationLeaf struct {
	URL            string       `json:"@id"`
	Catalog        catalogEntry `json:"catalogEntry"`
	PackageContent string       `json:"packageContent"`
	Registration   string       `json:"registration"`
}

type registrationPage struct {
	URL   string             `json:"@id"`
	Lower string             `json:"lower"`
	Upper string             `json:"upper"`
	Count int                `json:"count"`
	Items []registrationLeaf `json:"items"`
}

type registrationIndex struct {
	Count int                `json:"count"`
	Items []registrationPage `json:"items"`
}

func fromMetadata(m metadata) catalogEntry {
	return catalogEntry{ID: m.ID, Version: m.Version, Authors: m.Authors, Description: m.Description,
		Tags: strings.Fields(m.Tags), ProjectURL: m.ProjectURL, LicenseURL: m.LicenseURL,
		License: m.License, Groups: m.dependencyGroups(), Listed: true, PackageTypes: m.PackageTypes}
}

func hostedPackages(ctx context.Context, rt spi.Runtime, repo domain.Repository, id string, visit func(*spi.Coordinate) error) error {
	prefix := "v3-flatcontainer/"
	if id != "" {
		prefix += id + "/"
	}
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(a domain.Asset) error {
		if !strings.HasPrefix(a.Path, prefix) || !strings.HasSuffix(a.Path, ".nupkg") {
			return nil
		}
		p, coord, err := New().ParsePath(a.Path)
		if err != nil || coord == nil || p != a.Path {
			return nil
		}
		return visit(coord)
	})
}

func versionKeys[T any](entries map[string]T) []string {
	out := make([]string, 0, len(entries))
	for version := range entries {
		out = append(out, version)
	}
	slices.SortFunc(out, compareVersions)
	return out
}

func loadCatalog(ctx context.Context, rt spi.Runtime, repo domain.Repository, id, version string) (catalogEntry, error) {
	p := flatNuspecPath(id, version)
	if repo.Type == domain.RepoTypeProxy {
		up, opts := upstreamResource(ctx, rt, repo, "PackageBaseAddress", p, false)
		opts.MaxBytes, opts.ContentType = maxNuspecBytes, "application/xml"
		raw, err := spi.ReadProxyAsset(ctx, rt, up, p, opts)
		if err != nil {
			return catalogEntry{}, err
		}
		m, err := readNuspec(bytes.NewReader(raw))
		return fromMetadata(m), err
	}
	_, body, err := rt.GetAsset(ctx, repo, p)
	if err != nil {
		return catalogEntry{}, err
	}
	defer body.Close()
	m, err := readNuspec(body)
	return fromMetadata(m), err
}

func proxyRegistration(ctx context.Context, rt spi.Runtime, repo domain.Repository, p string) (map[string]catalogEntry, error) {
	var index registrationIndex
	if err := readProxyJSON(ctx, rt, repo, "RegistrationsBaseUrl", p, &index); err != nil {
		return nil, err
	}
	result := map[string]catalogEntry{}
	for i, page := range index.Items {
		if len(page.Items) == 0 && page.URL != "" {
			base, ok := upstreamURL(repo)
			if ok {
				up, u, ok := onUpstream(repo, base, page.URL)
				if ok {
					key := fmt.Sprintf("%s/pages/%d.json", strings.TrimSuffix(p, "/index.json"), i)
					raw, err := spi.ReadProxyAsset(ctx, rt, up, key, spi.ProxyCacheOptions{Mutable: true, MaxBytes: maxMetadataBytes,
						ContentType: "application/json", UpstreamPaths: []string{strings.TrimLeft(u.RequestURI(), "/")}})
					if err != nil {
						return nil, err
					}
					if err := json.Unmarshal(raw, &page); err != nil {
						return nil, domain.UpstreamError("invalid NuGet registration page", err)
					}
				}
			}
		}
		for _, leaf := range page.Items {
			if ver := normalizeVersion(leaf.Catalog.Version); ver != "" {
				result[ver] = leaf.Catalog
			}
		}
	}
	return result, nil
}

func servePackageIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, p string) error {
	ctx := r.Context()
	_, suffix, _ := strings.Cut(p, "/")
	id, leafName, _ := strings.Cut(suffix, "/")
	registration := strings.HasPrefix(p, "v3-registration/")
	members, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	entries := map[string]catalogEntry{}
	for _, repo := range members {
		versions := map[string]bool{}
		var proxyCatalog map[string]catalogEntry
		switch repo.Type {
		case domain.RepoTypeHosted:
			if err := hostedPackages(ctx, rt, repo, id, func(coord *spi.Coordinate) error {
				versions[coord.Version] = true
				return nil
			}); err != nil {
				return err
			}
		case domain.RepoTypeProxy:
			var index versionIndex
			err := readProxyJSON(ctx, rt, repo, "PackageBaseAddress", "v3-flatcontainer/"+id+"/index.json", &index)
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			for _, ver := range index.Versions {
				if ver := normalizeVersion(ver); ver != "" {
					versions[ver] = true
				}
			}
			if registration {
				proxyCatalog, err = proxyRegistration(ctx, rt, repo, "v3-registration/"+id+"/index.json")
				if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
					return err
				}
				for ver := range proxyCatalog {
					versions[ver] = true
				}
			}
		}
		for _, ver := range versionKeys(versions) {
			if _, exists := entries[ver]; exists {
				continue
			}
			entry := catalogEntry{ID: id, Version: ver, Listed: true}
			if registration {
				if catalog, found := proxyCatalog[ver]; found {
					entry = catalog
				} else {
					catalog, err := loadCatalog(ctx, rt, repo, id, ver)
					if err == nil {
						entry = catalog
					} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
						return err
					}
				}
			}
			if !strings.EqualFold(entry.ID, id) {
				entry.ID = id
			}
			entry.Version = ver
			if entry.Groups == nil {
				entry.Groups = []dependencyGroup{}
			}
			entries[ver] = entry
		}
	}
	if len(entries) == 0 {
		return domain.NotFound("NuGet package not found")
	}
	versions := versionKeys(entries)
	if !registration {
		return serveJSON(w, r, versionIndex{Versions: versions})
	}

	base := endpoint(req.BaseURL, req.Repository.Name)
	reg := base + "v3-registration/" + id + "/index.json"
	leaves := make([]registrationLeaf, 0, len(versions))
	for _, version := range versions {
		entry := entries[version]
		entry.PackageContent = base + flatPackagePath(id, version)
		leafURL := base + "v3-registration/" + id + "/" + version + ".json"
		entry.URL = leafURL + "/catalog.json"
		leaves = append(leaves, registrationLeaf{leafURL, entry, entry.PackageContent, reg})
		if leafName == version+".json" {
			return serveJSON(w, r, struct {
				URL            string `json:"@id"`
				Catalog        string `json:"catalogEntry"`
				Listed         bool   `json:"listed"`
				PackageContent string `json:"packageContent"`
				Registration   string `json:"registration"`
			}{leafURL, entry.URL, entry.Listed, entry.PackageContent, reg})
		}
		if leafName == version+".json/catalog.json" {
			return serveJSON(w, r, entry)
		}
	}
	if leafName != "index.json" {
		return domain.NotFound("NuGet version not found")
	}
	pages := make([]registrationPage, 0, (len(leaves)+63)/64)
	for i := 0; i < len(leaves); i += 64 {
		end := min(i+64, len(leaves))
		pages = append(pages, registrationPage{
			URL:   fmt.Sprintf("%s#page/%s/%s", reg, versions[i], versions[end-1]),
			Lower: versions[i], Upper: versions[end-1], Count: end - i, Items: leaves[i:end],
		})
	}
	return serveJSON(w, r, registrationIndex{Count: len(pages), Items: pages})
}

type searchVersion struct {
	URL       string `json:"@id"`
	Version   string `json:"version"`
	Downloads int64  `json:"downloads"`
}

type searchItem struct {
	URL            string          `json:"@id"`
	ID             string          `json:"id"`
	Version        string          `json:"version"`
	Description    string          `json:"description"`
	Authors        textList        `json:"authors"`
	Tags           textList        `json:"tags"`
	ProjectURL     string          `json:"projectUrl,omitempty"`
	TotalDownloads int64           `json:"totalDownloads"`
	Versions       []searchVersion `json:"versions"`
	Registration   string          `json:"registration"`
	PackageTypes   []packageType   `json:"packageTypes"`
}

type searchResult struct {
	TotalHits int          `json:"totalHits"`
	Data      []searchItem `json:"data"`
}

func serveSearch(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	ctx := r.Context()
	query := r.URL.Query()
	q := strings.ToLower(strings.TrimSpace(query.Get("q")))
	skip, _ := strconv.Atoi(query.Get("skip"))
	take, err := strconv.Atoi(query.Get("take"))
	if err != nil {
		take = 20
	}
	skip, take = max(0, skip), min(1000, max(0, take))
	prerelease, _ := strconv.ParseBool(query.Get("prerelease"))
	members, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	items := map[string]searchItem{}
	base := endpoint(req.BaseURL, req.Repository.Name)
	localize := func(item searchItem, id string) searchItem {
		item.URL = base + "v3-registration/" + id + "/index.json"
		item.Registration = item.URL
		if len(item.PackageTypes) == 0 {
			item.PackageTypes = []packageType{{Name: "Dependency"}}
		}
		for i := range item.Versions {
			item.Versions[i].URL = base + "v3-registration/" + id + "/" + item.Versions[i].Version + ".json"
		}
		return item
	}
	for _, repo := range members {
		switch repo.Type {
		case domain.RepoTypeProxy:
			upQuery := url.Values{"q": {query.Get("q")}, "prerelease": {strconv.FormatBool(prerelease)}, "semVerLevel": {"2.0.0"}}
			if req.Repository.Type == domain.RepoTypeProxy {
				upQuery.Set("skip", strconv.Itoa(skip))
				upQuery.Set("take", strconv.Itoa(take))
			} else {
				upQuery.Set("skip", "0")
				upQuery.Set("take", strconv.Itoa(1000))
			}
			result, err := readSearch(ctx, rt, repo, upQuery)
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			localized := make([]searchItem, 0, len(result.Data))
			for _, item := range result.Data {
				id := strings.ToLower(item.ID)
				if !packageID.MatchString(id) {
					continue
				}
				versions := make([]searchVersion, 0, len(item.Versions))
				for _, v := range item.Versions {
					if v.Version = normalizeVersion(v.Version); v.Version != "" {
						versions = append(versions, v)
					}
				}
				item.Versions = versions
				item = localize(item, id)
				localized = append(localized, item)
				if _, exists := items[id]; !exists {
					items[id] = item
				}
			}
			if req.Repository.Type == domain.RepoTypeProxy {
				result.Data = localized
				return serveJSON(w, r, result)
			}
		case domain.RepoTypeHosted:
			versions := map[string]map[string]bool{}
			err := hostedPackages(ctx, rt, repo, "", func(coord *spi.Coordinate) error {
				if prerelease || !strings.Contains(coord.Version, "-") {
					if versions[coord.Name] == nil {
						versions[coord.Name] = map[string]bool{}
					}
					versions[coord.Name][coord.Version] = true
				}
				return nil
			})
			if err != nil {
				return err
			}
			for id, known := range versions {
				if _, exists := items[id]; exists {
					continue
				}
				ordered := versionKeys(known)
				latest := ordered[len(ordered)-1]
				entry, err := loadCatalog(ctx, rt, repo, id, latest)
				if err != nil {
					if !domain.IsCode(err, domain.ErrCodeNotFound) {
						return err
					}
					continue
				}
				if !strings.Contains(strings.ToLower(entry.ID+" "+entry.Description+" "+strings.Join(entry.Tags, " ")), q) {
					continue
				}
				item := searchItem{ID: entry.ID, Version: latest, Description: entry.Description, Tags: entry.Tags, ProjectURL: entry.ProjectURL, PackageTypes: entry.PackageTypes}
				item.Authors = []string{}
				for a := range strings.SplitSeq(entry.Authors, ",") {
					if author := strings.TrimSpace(a); author != "" {
						item.Authors = append(item.Authors, author)
					}
				}
				if item.Tags == nil {
					item.Tags = []string{}
				}
				for _, v := range ordered {
					item.Versions = append(item.Versions, searchVersion{Version: v})
				}
				items[id] = localize(item, id)
			}
		}
	}
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	skip = min(skip, len(ids))
	out := searchResult{TotalHits: len(ids), Data: make([]searchItem, 0, min(take, len(ids)-skip))}
	for _, id := range ids[skip : skip+min(take, len(ids)-skip)] {
		out.Data = append(out.Data, items[id])
	}
	return serveJSON(w, r, out)
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("NuGet reindex requires a hosted repository")
	}
	packages := map[string]map[string]bool{}
	err := hostedPackages(ctx, rt, repo, "", func(coord *spi.Coordinate) error {
		if packages[coord.Name] == nil {
			packages[coord.Name] = map[string]bool{}
		}
		packages[coord.Name][coord.Version] = true
		return nil
	})
	var result spi.ReindexResult
	if err != nil {
		return result, err
	}
	var stale []string
	err = spi.WalkRepositoryAssets(ctx, rt, repo.ID, "v3-flatcontainer/", func(a domain.Asset) error {
		if strings.HasSuffix(a.Path, "/index.json") && strings.Count(a.Path, "/") == 2 {
			id := strings.Split(a.Path, "/")[1]
			if packages[id] == nil {
				stale = append(stale, a.Path)
			}
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	for _, p := range stale {
		if err := rt.DeleteAsset(ctx, repo, p); err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return result, err
		}
	}
	for id, versions := range packages {
		index := versionIndex{Versions: versionKeys(versions)}
		raw, _ := json.Marshal(index)
		_, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "v3-flatcontainer/" + id + "/index.json",
			ContentType: "application/json", Body: bytes.NewReader(raw)})
		if err != nil {
			return result, err
		}
		result.ArtifactsIndexed += int64(len(versions))
		result.MetadataUpdated++
	}
	return result, nil
}
