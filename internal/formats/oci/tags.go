package oci

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type listingPage struct {
	last  string
	limit int
}

func parseListingPage(r *http.Request, validLast func(string) bool) (listingPage, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return listingPage{}, domain.InvalidInput("invalid pagination query")
	}
	page := listingPage{last: query.Get("last"), limit: -1}
	if len(query["last"]) > 1 || query.Has("last") && !validLast(page.last) {
		return listingPage{}, domain.InvalidInput("invalid last pagination value")
	}
	if query.Has("n") {
		n, err := strconv.Atoi(query.Get("n"))
		if err != nil || n < 0 || len(query["n"]) != 1 {
			return listingPage{}, domain.InvalidInput("n must be a non-negative integer")
		}
		page.limit = n
	}
	return page, nil
}

func (p listingPage) selectItems(w http.ResponseWriter, r *http.Request, items map[string]struct{}) []string {
	result := make([]string, 0, len(items))
	for item := range items {
		if item > p.last {
			result = append(result, item)
		}
	}
	sort.Strings(result)
	if p.limit > 0 && len(result) > p.limit {
		result = result[:p.limit]
		query := r.URL.Query()
		query.Set("last", result[len(result)-1])
		next := url.URL{Path: r.URL.Path, RawQuery: query.Encode()}
		w.Header().Set("Link", "<"+next.String()+">; rel=\"next\"")
	}
	return result
}

func (d *Driver) handleListing(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, image string, rt spi.Runtime) {
	validLast := tagNameRe.MatchString
	if image == "" {
		validLast = isValidImageName
	}
	page, err := parseListingPage(r, validLast)
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "PAGINATION_NUMBER_INVALID", err.Error())
		return
	}
	items := make(map[string]struct{})
	if page.limit != 0 {
		if err := collectListing(r.Context(), rt, repo, principal, image, items); err != nil {
			writeDomainOCIError(w, err)
			return
		}
	}

	selected := page.selectItems(w, r, items)
	var body []byte
	if image == "" {
		body, _ = json.Marshal(struct {
			Repositories []string `json:"repositories"`
		}{selected})
	} else {
		body, _ = json.Marshal(struct {
			Name string   `json:"name"`
			Tags []string `json:"tags"`
		}{image, selected})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func collectListing(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image string, items map[string]struct{}) error {
	members := []domain.Repository{repo}
	if repo.Type == domain.RepoTypeGroup {
		var err error
		members, err = rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			return err
		}
	}
	prefix := "manifests/"
	if image != "" {
		prefix = tagManifestPrefix + image + "/"
	}
	for _, member := range members {
		collect := func(path, item string) error {
			allowed, err := visibleListingAsset(ctx, rt, member, principal, path)
			if allowed {
				items[item] = struct{}{}
			}
			return err
		}
		err := walkListingAssets(ctx, rt, member.ID, prefix, func(asset domain.Asset) error {
			key, ok := parseManifestKey(asset.Path)
			if !ok {
				return nil
			}
			if image != "" {
				if key.kind == tagManifestPrefix && key.image == image {
					return collect(asset.Path, key.ref)
				}
				return nil
			}
			if key.image != "" {
				return collect(asset.Path, key.image)
			}
			return collectLegacyCatalogAsset(ctx, rt, member, asset, collect)
		})
		if err != nil {
			return err
		}
		if member.Type == domain.RepoTypeProxy && image != "" {
			if err := collectUpstreamTags(ctx, rt, member, image, func(tag string) error {
				return collect(prefix+tag, tag)
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkListingAssets(ctx context.Context, rt spi.Runtime, repoID domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	if walker, ok := rt.(spi.RepositoryAssetWalker); ok {
		return walker.WalkRepositoryAssets(ctx, repoID, prefix, visit)
	}
	assets, err := rt.ListAssets(ctx, repoID, prefix, math.MaxInt)
	if err != nil {
		return err
	}
	for _, asset := range assets {
		if err := visit(asset); err != nil {
			return err
		}
	}
	return nil
}

func visibleListingAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, assetPath string) (bool, error) {
	// Resolved members carry the complete authorization chain in GroupAncestors.
	err := rt.Authorize(spi.ProtocolAssetContext(ctx, rt, repo, assetPath), principal, repo, domain.PermRead)
	if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
		return false, nil
	}
	return err == nil, err
}

func collectLegacyCatalogAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset, collect func(string, string) error) error {
	catalog, ok := rt.(interface {
		GetAssetArtifact(context.Context, domain.Repository, domain.Asset) (domain.Artifact, error)
	})
	if !ok || asset.ArtifactID == nil {
		return nil
	}
	artifact, err := catalog.GetAssetArtifact(ctx, repo, asset)
	if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
		return nil
	}
	if err == nil && isValidImageName(artifact.Name) {
		return collect(asset.Path, artifact.Name)
	}
	return err
}

const (
	maxTagPageBytes     = 4 << 20
	upstreamTagPageSize = 1000
)

func collectUpstreamTags(ctx context.Context, rt spi.Runtime, repo domain.Repository, image string, visit func(string) error) error {
	endpoint := "v2/" + image + "/tags/list"
	seen := make(map[string]bool)
	first := endpoint + "?n=" + strconv.Itoa(upstreamTagPageSize)
	var fallbackLast string
	for page := first; page != ""; {
		if seen[page] {
			return domain.UpstreamError("upstream tag pagination repeated a page", nil)
		}
		seen[page] = true
		var response *spi.UpstreamResponse
		var err error
		if smart, ok := rt.(spi.SmartProxyRuntime); ok {
			response, err = smart.FetchUpstreamWithOptions(ctx, repo, page, spi.UpstreamFetchOptions{ResourcePath: endpoint})
		} else {
			response, err = rt.FetchUpstream(ctx, repo, page)
		}
		if err != nil {
			if page == first && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized)) {
				return nil
			}
			return err
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			if page == first && (response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized) {
				return nil
			}
			return domain.UpstreamError("upstream tag listing returned HTTP "+strconv.Itoa(response.StatusCode), nil)
		}
		raw, err := io.ReadAll(io.LimitReader(response.Body, maxTagPageBytes+1))
		response.Body.Close()
		if err != nil {
			return domain.UpstreamError("read upstream tag page", err)
		}
		var result struct {
			Tags []string `json:"tags"`
		}
		if len(raw) > maxTagPageBytes || json.Unmarshal(raw, &result) != nil {
			return domain.UpstreamError("invalid or oversized upstream tag page", nil)
		}
		var lastTag string
		for _, tag := range result.Tags {
			if tagNameRe.MatchString(tag) {
				lastTag = tag
				if err := visit(tag); err != nil {
					return err
				}
			}
		}
		page, err = upstreamTagNext(repo, endpoint, response)
		if err != nil {
			return err
		}
		// Older upstreams paginate with last and omit Link even for a full page.
		if page == "" && len(result.Tags) == upstreamTagPageSize && lastTag != "" && lastTag != fallbackLast {
			fallbackLast = lastTag
			page = first + "&last=" + url.QueryEscape(lastTag)
		}
	}
	return nil
}

var (
	upstreamLink = regexp.MustCompile(`<([^>]*)>([^<]*)`)
	linkRelation = regexp.MustCompile(`(?i)(?:^|;)\s*rel\s*=\s*(?:"([^"]*)"|([^;,\s]+))`)
)

func upstreamTagNext(repo domain.Repository, endpoint string, response *spi.UpstreamResponse) (string, error) {
	for _, header := range response.Header.Values("Link") {
		for _, match := range upstreamLink.FindAllStringSubmatch(header, -1) {
			rel := linkRelation.FindStringSubmatch(match[2])
			if rel == nil || !strings.Contains(" "+rel[1]+rel[2]+" ", " next ") {
				continue
			}
			// Only reuse the query of a continuation on the same listing endpoint.
			base := response.URL
			if base == "" && repo.Upstream != nil {
				base = strings.TrimRight(repo.Upstream.URL, "/") + "/" + endpoint
			}
			if base == "" {
				base = "/" + endpoint
			}
			current, currentErr := url.Parse(base)
			reference, err := url.Parse(match[1])
			if currentErr != nil || err != nil {
				return "", domain.UpstreamError("invalid upstream tag continuation", nil)
			}
			next := current.ResolveReference(reference)
			if next.Scheme != current.Scheme || !strings.EqualFold(next.Host, current.Host) || next.User != nil ||
				next.EscapedPath() != current.EscapedPath() || next.RawQuery == "" {
				return "", domain.UpstreamError("upstream tag continuation left the listing endpoint", nil)
			}
			return endpoint + "?" + next.RawQuery, nil
		}
	}
	return "", nil
}
