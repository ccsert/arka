package nuget

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxMetadataBytes = 16 << 20

type serviceResource struct {
	ID   string          `json:"@id"`
	Type json.RawMessage `json:"@type"`
}

type serviceIndex struct {
	Version   string            `json:"version"`
	Resources []serviceResource `json:"resources"`
}

func localServiceIndex(req spi.ProtocolRequest) serviceIndex {
	base := endpoint(req.BaseURL, req.Repository.Name)
	index := serviceIndex{Version: "3.0.0"}
	add := func(suffix, kind string) {
		raw, _ := json.Marshal(kind)
		index.Resources = append(index.Resources, serviceResource{base + suffix, raw})
	}
	add("v3-flatcontainer/", "PackageBaseAddress/3.0.0")
	add("v3-registration/", "RegistrationsBaseUrl")
	add("v3-registration/", "RegistrationsBaseUrl/3.6.0")
	add("v3/search", "SearchQueryService")
	add("v3/search", "SearchQueryService/3.5.0")
	add(publishPath, "PackagePublish/2.0.0")
	return index
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func upstreamURL(repo domain.Repository) (*url.URL, bool) {
	if repo.Upstream == nil {
		return nil, false
	}
	u, err := url.Parse(repo.Upstream.URL)
	return u, err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil
}

func onUpstream(repo domain.Repository, base *url.URL, href string) (domain.Repository, *url.URL, bool) {
	u, err := base.Parse(href)
	if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return repo, nil, false
	}
	sameOrigin := strings.EqualFold(origin(u), origin(base))
	publicNuGet := base.Host == "api.nuget.org" && u.Scheme == "https" && u.Port() == "" && strings.HasSuffix(u.Host, ".nuget.org")
	if !sameOrigin && !publicNuGet {
		return repo, nil, false
	}
	up := *repo.Upstream
	up.URL = origin(u)
	if !sameOrigin {
		up.Username, up.Password, up.BearerToken = "", "", ""
	}
	repo.Upstream = &up
	return repo, u, true
}

func upstreamRoot(repo domain.Repository, base *url.URL) (domain.Repository, []string) {
	dir := strings.Trim(base.EscapedPath(), "/")
	indices := []string{"v3/index.json", "index.json"}
	if strings.HasSuffix(dir, "/index.json") || dir == "index.json" {
		indices = []string{dir}
	} else if dir != "" {
		indices = []string{dir + "/v3/index.json", dir + "/index.json"}
	}
	up := *repo.Upstream
	up.URL = origin(base)
	repo.Upstream = &up
	return repo, indices
}

func upstreamResource(ctx context.Context, rt spi.Runtime, repo domain.Repository, kind, local string, mutable bool) (domain.Repository, spi.ProxyCacheOptions) {
	opts := spi.ProxyCacheOptions{Mutable: mutable}
	if mutable {
		opts.MaxBytes, opts.ContentType = maxMetadataBytes, "application/json"
	}
	base, ok := upstreamURL(repo)
	if !ok {
		return repo, opts
	}
	root, indices := upstreamRoot(repo, base)
	fallback := strings.TrimSuffix(strings.Trim(base.EscapedPath(), "/"), "/")
	if strings.HasSuffix(fallback, "index.json") {
		fallback = strings.TrimSuffix(strings.TrimSuffix(fallback, "index.json"), "/")
	}
	opts.UpstreamPaths = []string{strings.TrimLeft(fallback+"/"+local, "/")}
	raw, err := spi.ReadProxyAsset(ctx, rt, root, "v3/index.json", spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/json", UpstreamPaths: indices, MaxBytes: maxMetadataBytes,
	})
	if err != nil {
		return root, opts
	}
	var index serviceIndex
	if json.Unmarshal(raw, &index) != nil {
		return root, opts
	}
	// Prefer the most capable registration/search version when aliases are also present.
	var selected string
	best := -1
	for _, resource := range index.Resources {
		var kinds []string
		var single string
		if json.Unmarshal(resource.Type, &single) == nil {
			kinds = []string{single}
		} else {
			_ = json.Unmarshal(resource.Type, &kinds)
		}
		for _, candidate := range kinds {
			prefix, version, _ := strings.Cut(candidate, "/")
			if kind != prefix {
				continue
			}
			rank := 0
			if version != "" {
				rank = 1
			}
			if version == "3.6.0" || version == "3.5.0" {
				rank = 2
			}
			if rank > best && resource.ID != "" {
				selected, best = resource.ID, rank
			}
		}
	}
	if selected == "" {
		return root, opts
	}
	document := *base
	if !strings.HasSuffix(document.Path, ".json") {
		document.Path = "/" + indices[0]
		document.RawPath = ""
	}
	discovered, u, ok := onUpstream(repo, &document, selected)
	if !ok {
		return root, opts
	}
	p := strings.TrimLeft(u.EscapedPath(), "/")
	if kind != "SearchQueryService" {
		_, suffix, _ := strings.Cut(local, "/")
		p = strings.TrimRight(p, "/") + "/" + suffix
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	if strings.EqualFold(discovered.Upstream.URL, root.Upstream.URL) && p != opts.UpstreamPaths[0] {
		opts.UpstreamPaths = append([]string{p}, opts.UpstreamPaths...)
	} else {
		opts.UpstreamPaths = []string{p}
	}
	return discovered, opts
}

func readProxyJSON(ctx context.Context, rt spi.Runtime, repo domain.Repository, kind, p string, target any) error {
	up, opts := upstreamResource(ctx, rt, repo, kind, p, true)
	raw, err := spi.ReadProxyAsset(ctx, rt, up, p, opts)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return domain.UpstreamError("invalid NuGet upstream JSON", err)
	}
	return nil
}

func readSearch(ctx context.Context, rt spi.Runtime, repo domain.Repository, query url.Values) (searchResult, error) {
	up, opts := upstreamResource(ctx, rt, repo, "SearchQueryService", "v3/search", false)
	for i, p := range opts.UpstreamPaths {
		separator := "?"
		if strings.Contains(p, "?") {
			separator = "&"
		}
		opts.UpstreamPaths[i] = p + separator + query.Encode()
	}
	if len(opts.UpstreamPaths) == 0 {
		opts.UpstreamPaths = []string{"v3/search?" + query.Encode()}
	}
	// Avoid persisting unbounded user-controlled search query keys as repository assets.
	response, err := spi.FetchProxyUpstream("v3/search", opts, func(p string) (*spi.UpstreamResponse, error) {
		return rt.FetchUpstream(ctx, up, p)
	})
	var result searchResult
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return result, domain.NotFound("NuGet upstream search not found")
	}
	if response.StatusCode != http.StatusOK {
		return result, domain.UpstreamError("NuGet upstream search failed", nil)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxMetadataBytes+1))
	if err != nil || len(raw) > maxMetadataBytes {
		return result, domain.UpstreamError("invalid or oversized NuGet upstream search", err)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, domain.UpstreamError("invalid NuGet upstream search JSON", err)
	}
	return result, nil
}
