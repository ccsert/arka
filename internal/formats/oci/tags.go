package oci

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type listingPage struct {
	last        string
	limit       int
	search      string
	versionDesc bool
	imagesOnly  bool
}

func parseListingPage(r *http.Request, validLast func(string) bool, tags bool) (listingPage, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return listingPage{}, domain.InvalidInput("invalid pagination query")
	}
	page := listingPage{imagesOnly: query.Get("view") == "images", last: query.Get("last"), limit: -1}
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
	if query.Has("order") {
		if !tags || len(query["order"]) != 1 || query.Get("order") != "version-desc" {
			return listingPage{}, domain.InvalidInput("unsupported listing order")
		}
		page.versionDesc = true
	}
	if query.Has("q") {
		if len(query["q"]) != 1 || len(query.Get("q")) > 255 {
			return listingPage{}, domain.InvalidInput("q must be a single search term of at most 255 bytes")
		}
		page.search = strings.ToLower(strings.TrimSpace(query.Get("q")))
	}
	if page.search != "" || page.versionDesc {
		if page.limit < 0 {
			page.limit = 50
		}
		if page.limit > 1000 {
			return listingPage{}, domain.InvalidInput("n must not exceed 1000 when searching or sorting by version")
		}
	}
	return page, nil
}

func (p listingPage) matches(item string, tagSearch bool) bool {
	if p.search == "" {
		return true
	}
	candidate := strings.ToLower(item)
	if tagSearch {
		return strings.HasPrefix(candidate, p.search)
	}
	return strings.Contains(candidate, p.search)
}

func (p listingPage) selectItems(w http.ResponseWriter, r *http.Request, items map[string]struct{}) []string {
	result := make([]string, 0, len(items))
	for item := range items {
		if p.afterCursor(item) {
			result = append(result, item)
		}
	}
	slices.SortFunc(result, p.compare)
	if p.limit > 0 && len(result) > p.limit {
		result = result[:p.limit]
		query := r.URL.Query()
		query.Set("last", result[len(result)-1])
		next := url.URL{Path: r.URL.Path, RawQuery: query.Encode()}
		w.Header().Set("Link", "<"+next.String()+">; rel=\"next\"")
	}
	return result
}

func compareTags(a, b string) int {
	if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func (d *Driver) handleListing(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, image string, rt spi.Runtime) {
	validLast := tagNameRe.MatchString
	if image == "" {
		validLast = isValidImageName
	}
	page, err := parseListingPage(r, validLast, image != "")
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "PAGINATION_NUMBER_INVALID", err.Error())
		return
	}
	items := make(map[string]struct{})
	if page.limit != 0 {
		if err := collectListing(r.Context(), rt, repo, principal, image, page, items); err != nil {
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

func collectListing(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image string, page listingPage, items map[string]struct{}) error {
	members := []domain.Repository{repo}
	if repo.Type == domain.RepoTypeGroup {
		var err error
		members, err = rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			return err
		}
	}
	if prep, ok := rt.(interface {
		PrepareListingContext(context.Context, domain.Principal, []domain.Repository) (context.Context, error)
	}); ok {
		var err error
		ctx, err = prep.PrepareListingContext(ctx, principal, members)
		if err != nil {
			return err
		}
	}
	prefix := "manifests/"
	if image != "" {
		prefix = tagManifestPrefix + image + "/"
	}
	var proxyMembers []domain.Repository
	hasLocalMember := false
	for _, member := range members {
		if member.Type != domain.RepoTypeProxy {
			hasLocalMember = true
		}
		collect := func(ctx context.Context, path, item string) error {
			if _, exists := items[item]; exists {
				return nil
			}
			if !page.matches(item, image != "") || !page.afterCursor(item) {
				return nil
			}
			allowed, err := visibleListingAsset(ctx, rt, member, principal, path)
			if allowed {
				items[item] = struct{}{}
			}
			return err
		}
		var legacyAssets []domain.Asset
		err := walkListingAssets(ctx, rt, member.ID, prefix, func(asset domain.Asset) error {
			if page.imagesOnly && asset.RoleOverride == string(spi.Evidence) {
				return nil
			}
			key, ok := parseManifestKey(asset.Path)
			if !ok || key.kind == deletedDigestSuffix {
				return nil
			}
			if image != "" {
				if key.kind == tagManifestPrefix && key.image == image {
					return collect(ctx, asset.Path, key.ref)
				}
				return nil
			}
			if key.image != "" {
				return collect(ctx, asset.Path, key.image)
			}
			if asset.ArtifactID != nil {
				legacyAssets = append(legacyAssets, asset)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(legacyAssets) > 0 {
			if err := collectLegacyCatalogAssets(ctx, rt, member, legacyAssets, func(path, img string) error {
				return collect(ctx, path, img)
			}); err != nil {
				return err
			}
		}
		if member.Type == domain.RepoTypeProxy && image != "" && !page.imagesOnly {
			proxyMembers = append(proxyMembers, member)
		}
	}
	if len(proxyMembers) == 0 {
		return nil
	}
	// Standalone proxy repositories keep strict single-upstream semantics.
	if repo.Type == domain.RepoTypeProxy {
		member := proxyMembers[0]
		upstreamCtx, cancel := context.WithTimeout(ctx, upstreamTagTimeout)
		defer cancel()
		budget := &upstreamTagBudget{upstreamCtx, maxUpstreamTagPages}
		return collectUpstreamTags(budget, rt, member, image, func(tag string) error {
			if !page.matches(tag, true) || !page.afterCursor(tag) {
				return nil
			}
			allowed, err := visibleListingAsset(budget.ctx, rt, member, principal, prefix+tag)
			if allowed {
				items[tag] = struct{}{}
			}
			return err
		})
	}
	return collectGroupUpstreamTags(ctx, rt, proxyMembers, principal, image, prefix, page, items, hasLocalMember)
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

func collectLegacyCatalogAssets(ctx context.Context, rt spi.Runtime, repo domain.Repository, assets []domain.Asset, collect func(string, string) error) error {
	if batch, ok := rt.(interface {
		GetAssetArtifacts(context.Context, domain.Repository, []domain.Asset) (map[domain.AssetID]domain.Artifact, error)
	}); ok {
		const chunkSize = 500
		for start := 0; start < len(assets); start += chunkSize {
			chunk := assets[start:min(start+chunkSize, len(assets))]
			resolved, err := batch.GetAssetArtifacts(ctx, repo, chunk)
			if err != nil {
				return err
			}
			for _, asset := range chunk {
				art, ok := resolved[asset.ID]
				if !ok || !isValidImageName(art.Name) {
					continue
				}
				if err := collect(asset.Path, art.Name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, asset := range assets {
		if err := collectLegacyCatalogAsset(ctx, rt, repo, asset, collect); err != nil {
			return err
		}
	}
	return nil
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
	maxTagPageBytes             = 4 << 20
	upstreamTagPageSize         = 1000
	maxUpstreamTagPages         = 128
	upstreamTagTimeout          = 20 * time.Second
	groupUpstreamMemberTimeout  = 5 * time.Second
	maxGroupUpstreamConcurrency = 4
)

type groupUpstreamResult struct {
	tags []string
	err  error
}

func collectGroupUpstreamTags(
	ctx context.Context,
	rt spi.Runtime,
	proxyMembers []domain.Repository,
	principal domain.Principal,
	image, prefix string,
	page listingPage,
	items map[string]struct{},
	hasLocalMember bool,
) error {
	groupCtx, cancel := context.WithTimeout(ctx, upstreamTagTimeout)
	defer cancel()

	results := make([]groupUpstreamResult, len(proxyMembers))
	sem := make(chan struct{}, min(len(proxyMembers), maxGroupUpstreamConcurrency))
	var wg sync.WaitGroup
	for i, member := range proxyMembers {
		wg.Add(1)
		go func(idx int, repo domain.Repository) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-groupCtx.Done():
				results[idx].err = domain.UpstreamError("upstream tag listing canceled or timed out", groupCtx.Err())
				return
			}
			memberCtx, memberCancel := context.WithTimeout(groupCtx, groupUpstreamMemberTimeout)
			defer memberCancel()
			budget := &upstreamTagBudget{ctx: memberCtx, pages: maxUpstreamTagPages}
			var tags []string
			err := collectUpstreamTags(budget, rt, repo, image, func(tag string) error {
				if page.matches(tag, true) && page.afterCursor(tag) {
					tags = append(tags, tag)
				}
				return nil
			})
			results[idx] = groupUpstreamResult{tags: tags, err: err}
		}(i, member)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return domain.UpstreamError("upstream tag listing canceled or timed out", err)
	}

	var firstUpstreamErr error
	anyHealthyUpstream := false
	for i, res := range results {
		if res.err != nil {
			if !domain.IsCode(res.err, domain.ErrCodeUpstreamError) {
				return res.err
			}
			if firstUpstreamErr == nil {
				firstUpstreamErr = res.err
			}
			continue
		}
		anyHealthyUpstream = true
		member := proxyMembers[i]
		for _, tag := range res.tags {
			allowed, err := visibleListingAsset(ctx, rt, member, principal, prefix+tag)
			if err != nil {
				return err
			}
			if allowed {
				items[tag] = struct{}{}
			}
		}
	}
	if firstUpstreamErr != nil && !hasLocalMember && !anyHealthyUpstream && len(items) == 0 {
		return firstUpstreamErr
	}
	return nil
}

type upstreamTagBudget struct {
	ctx   context.Context
	pages int
}

func (b *upstreamTagBudget) check() error {
	if err := b.ctx.Err(); err != nil {
		return domain.UpstreamError("upstream tag listing canceled or timed out", err)
	}
	return nil
}

func collectUpstreamTags(budget *upstreamTagBudget, rt spi.Runtime, repo domain.Repository, image string, visit func(string) error) error {
	ctx := budget.ctx
	endpoint := "v2/" + image + "/tags/list"
	seenPages, seenTags := make(map[string]bool), make(map[string]bool)
	first := endpoint + "?n=" + strconv.Itoa(upstreamTagPageSize)
	for page := first; page != ""; {
		if err := budget.check(); err != nil {
			return err
		}
		_, query, _ := strings.Cut(page, "?")
		params, err := url.ParseQuery(query)
		if err != nil {
			return domain.UpstreamError("invalid upstream tag cursor", err)
		}
		cursor := params.Encode()
		if seenPages[cursor] {
			return domain.UpstreamError("upstream tag pagination repeated a cursor", nil)
		}
		seenPages[cursor] = true
		if budget.pages <= 0 {
			return domain.UpstreamError("upstream tag pagination exceeded the page budget", nil)
		}
		budget.pages--
		var response *spi.UpstreamResponse
		if smart, ok := rt.(spi.SmartProxyRuntime); ok {
			response, err = smart.FetchUpstreamWithOptions(ctx, repo, page, spi.UpstreamFetchOptions{ResourcePath: endpoint, Discovery: true})
		} else {
			response, err = rt.FetchUpstream(ctx, repo, page)
		}
		if err != nil {
			if ctx.Err() == nil && page == first && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized)) {
				return nil
			}
			return domain.UpstreamError("fetch upstream tag page", err)
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			if err := budget.check(); err != nil {
				return err
			}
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
		newTags := make(map[string]bool)
		for _, tag := range result.Tags {
			if !tagNameRe.MatchString(tag) {
				continue
			}
			lastTag = tag
			if !seenTags[tag] {
				seenTags[tag], newTags[tag] = true, true
				if err := visit(tag); err != nil {
					if budgetErr := budget.check(); budgetErr != nil {
						return budgetErr
					}
					return err
				}
			}
		}
		next, err := upstreamListingNext(repo, endpoint, response)
		if err != nil {
			return err
		}
		// Older upstreams paginate with last and omit Link even for a full page.
		if next == "" && len(result.Tags) == upstreamTagPageSize && lastTag != "" {
			next = first + "&last=" + url.QueryEscape(lastTag)
		}
		if len(newTags) == 0 && (next != "" || page != first && len(result.Tags) > 0) {
			return domain.UpstreamError("upstream tag pagination returned no new tags", nil)
		}
		if _, query, ok := strings.Cut(next, "?"); ok {
			values, err := url.ParseQuery(query)
			if err != nil {
				return domain.UpstreamError("invalid upstream tag cursor", err)
			}
			if values.Has("last") && !newTags[values.Get("last")] {
				return domain.UpstreamError("upstream tag pagination did not advance last", nil)
			}
		}
		page = next
	}
	return budget.check()
}

var (
	upstreamLink = regexp.MustCompile(`<([^>]*)>([^<]*)`)
	linkRelation = regexp.MustCompile(`(?i)(?:^|;)\s*rel\s*=\s*(?:"([^"]*)"|([^;,\s]+))`)
)

func upstreamListingNext(repo domain.Repository, endpoint string, response *spi.UpstreamResponse) (string, error) {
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
				return "", domain.UpstreamError("invalid upstream listing continuation", nil)
			}
			next := current.ResolveReference(reference)
			if next.Scheme != current.Scheme || !strings.EqualFold(next.Host, current.Host) || next.User != nil ||
				next.EscapedPath() != current.EscapedPath() || next.RawQuery == "" {
				return "", domain.UpstreamError("upstream continuation left the listing endpoint", nil)
			}
			return endpoint + "?" + next.RawQuery, nil
		}
	}
	return "", nil
}
