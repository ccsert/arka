package helm

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxIndexBytes = 32 << 20

type proxyIndex struct {
	entries map[string][]indexEntry
	charts  map[string]proxyChart // canonical download paths
	aliases map[string]proxyChart // download paths from earlier Arka indexes
}

type proxyChart struct {
	name, version string
	digest        string
	references    []string
}

const indexOriginTagPrefix = "helm-index-origin-v1:"

type indexOrigin struct {
	URL  string `json:"url"`
	ETag string `json:"etag"`
}

// The proxy asset persists the origin with its validator so a warm index can
// resolve relative references after restart without fetching the index again.
func readIndexOrigin(tag string) indexOrigin {
	if encoded, ok := strings.CutPrefix(tag, indexOriginTagPrefix); ok {
		var origin indexOrigin
		if json.Unmarshal([]byte(encoded), &origin) == nil {
			return origin
		}
	}
	return indexOrigin{ETag: tag}
}

func lookupProxyIndex(ctx context.Context, rt spi.Runtime, member spi.MetadataMember) (domain.Asset, error) {
	const indexPath = "index.yaml"
	ctx = spi.ProtocolAssetContext(ctx, rt, member.Repository, indexPath)
	return member.Lookup(ctx, rt, indexPath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/x-yaml", MaxBytes: maxIndexBytes,
		Fetch: func(ctx context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
			var origin indexOrigin
			cached, err := rt.HeadAsset(ctx, repo, relPath)
			if err == nil {
				origin = readIndexOrigin(cached.UpstreamETag)
			} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return nil, err
			}
			up, err := fetchHelmUpstream(ctx, rt, repo, relPath, spi.UpstreamFetchOptions{IfNoneMatch: origin.ETag})
			if err != nil {
				return nil, err
			}
			switch up.StatusCode {
			case http.StatusOK:
				origin = indexOrigin{URL: up.URL, ETag: up.ETag}
			case http.StatusNotModified:
				if up.URL != "" {
					origin.URL = up.URL
				}
				if up.ETag != "" {
					origin.ETag = up.ETag
				}
			default:
				return up, nil
			}
			data, _ := json.Marshal(origin)
			up.ETag = indexOriginTagPrefix + string(data)
			return up, nil
		},
	})
}

func fetchHelmUpstream(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	if upstream, ok := rt.(interface {
		FetchUpstreamWithOptions(context.Context, domain.Repository, string, spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error)
	}); ok {
		return upstream.FetchUpstreamWithOptions(ctx, repo, path, opts)
	}
	if opts.Reference != "" {
		return nil, domain.InvalidState("runtime does not support upstream protocol requests")
	}
	return rt.FetchUpstream(ctx, repo, path)
}

func (d *Driver) readProxyIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset) (proxyIndex, error) {
	baseURL := readIndexOrigin(asset.UpstreamETag).URL
	key := repo.ID.String() + ":" + asset.SHA256 + ":" + baseURL
	return d.proxyIndexes.Get(ctx, key, func() (proxyIndex, int, error) {
		raw, err := spi.ReadMetadataInput(ctx, rt, repo, asset, maxIndexBytes)
		if err != nil {
			return proxyIndex{}, 0, err
		}
		index := proxyIndex{
			entries: make(map[string][]indexEntry),
			charts:  make(map[string]proxyChart),
			aliases: make(map[string]proxyChart),
		}
		entries := parseIndexYAML(raw)
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			if !isValidChartName(name) {
				continue
			}
			for _, entry := range entries[name] {
				if !isValidVersion(entry.Version) {
					continue
				}
				chart := proxyChart{name: name, version: entry.Version, digest: chartDigest(entry.Digest)}
				localPath := chartPath(name, entry.Version)
				for _, ref := range entry.URLs {
					if baseURL != "" {
						ref = spi.ResolveUpstreamReference(baseURL, ref)
					}
					chart.references = append(chart.references, ref)
				}
				if _, exists := index.charts[localPath]; !exists {
					index.charts[localPath] = chart
				}
				legacyPath := "charts/" + name + "-" + entry.Version + ".tgz"
				if _, exists := index.aliases[legacyPath]; !exists {
					index.aliases[legacyPath] = chart
				}
				for _, ref := range entry.URLs {
					if u, err := url.Parse(ref); err == nil {
						filename := path.Base(u.Path)
						if strings.HasSuffix(filename, ".tgz") && !strings.Contains(filename, "\\") {
							alias := "charts/" + filename
							if _, exists := index.aliases[alias]; !exists {
								index.aliases[alias] = chart
							}
						}
					}
				}
				entry.Name = name
				entry.URLs = []string{localPath}
				index.entries[name] = append(index.entries[name], entry)
			}
		}
		return index, 2 * len(raw), nil
	})
}

type chartCandidate struct {
	repo  domain.Repository
	chart proxyChart
}

func (d *Driver) serveChartDownload(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, route parsedHelmRoute, rt spi.Runtime) {
	if req.Repository.Type == domain.RepoTypeHosted {
		if err := spi.ServeAsset(w, r, rt, req.Repository, route.cleanPath, spi.ServeAssetOptions{AllowPresignRedirect: true}); err != nil {
			writeError(w, err)
		}
		return
	}

	ctx := spi.ProtocolAssetContext(r.Context(), rt, req.Repository, route.cleanPath)
	r = r.WithContext(ctx)
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		writeError(w, err)
		return
	}
	group := req.Repository.Type == domain.RepoTypeGroup
	var fallback []chartCandidate
	var digest string
	var winnerKnown bool
	for _, member := range members {
		candidate := chartCandidate{repo: member.Repository}
		if member.Repository.Type == domain.RepoTypeProxy {
			if group && !member.Full {
				fallback = append(fallback, candidate)
				continue
			}
			asset, indexErr := lookupProxyIndex(ctx, rt, member)
			var index proxyIndex
			if indexErr == nil {
				index, indexErr = d.readProxyIndex(ctx, rt, member.Repository, asset)
			}
			if indexErr != nil && !indexUnavailable(indexErr) {
				writeError(w, indexErr)
				return
			}

			chart, listed := index.charts[route.cleanPath]
			if !listed {
				// Unlisted legacy layouts (including historical URL aliases)
				// are tried after all members that advertise the current path.
				candidate.chart = index.aliases[route.cleanPath]
				fallback = append(fallback, candidate)
				continue
			}
			candidate.chart = chart
			if !winnerKnown {
				digest = chart.digest
				winnerKnown = true
			}
		}

		asset, err := serveChartCandidate(w, r, rt, route, candidate, digest)
		if err == nil {
			return
		}
		if !group || !chartUnavailable(err) {
			writeError(w, err)
			return
		}
		if !winnerKnown && asset.SHA256 != "" {
			digest = chartDigest(asset.SHA256)
			winnerKnown = true
		}
	}

	for _, candidate := range fallback {
		_, err := serveChartCandidate(w, r, rt, route, candidate, digest)
		if err == nil {
			return
		}
		if !group || !chartUnavailable(err) {
			writeError(w, err)
			return
		}
	}
	writeError(w, domain.NotFound("helm chart not found"))
}

func chartUnavailable(err error) bool {
	return domain.IsCode(err, domain.ErrCodeNotFound) ||
		domain.IsCode(err, domain.ErrCodeUpstreamError) ||
		domain.IsCode(err, domain.ErrCodeStorageError) ||
		domain.IsCode(err, domain.ErrCodeChecksumMismatch)
}

func indexUnavailable(err error) bool {
	return chartUnavailable(err) || domain.IsCode(err, domain.ErrCodeForbidden)
}

func chartDigest(raw string) string {
	hash, err := hex.DecodeString(raw)
	if err != nil || len(hash) != 32 {
		return ""
	}
	return strings.ToLower(raw)
}

func serveChartCandidate(w http.ResponseWriter, r *http.Request, rt spi.Runtime, route parsedHelmRoute, candidate chartCandidate, expectedDigest string) (domain.Asset, error) {
	repo := candidate.repo
	ctx := r.Context()
	if repo.Type == domain.RepoTypeProxy {
		if digest := candidate.chart.digest; digest != "" {
			if expectedDigest != "" && expectedDigest != digest {
				return domain.Asset{}, domain.ChecksumMismatch("Helm chart differs from the selected index entry")
			}
			expectedDigest = digest
		}
		if err := resolveProxyChart(ctx, rt, route, candidate, expectedDigest); err != nil {
			return domain.Asset{}, err
		}
	}
	asset, body, err := openChartAsset(ctx, rt, repo, route.cleanPath)
	if err != nil {
		return asset, err
	}
	defer body.Close()
	if expectedDigest != "" && !strings.EqualFold(expectedDigest, asset.SHA256) {
		return asset, domain.ChecksumMismatch("Helm chart differs from the selected index entry")
	}
	return asset, serveOpenedChart(w, r, asset, body)
}

func openChartAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if guarded, ok := rt.(interface {
		GetDownloadAsset(context.Context, domain.Repository, string) (domain.Asset, io.ReadCloser, error)
	}); ok {
		return guarded.GetDownloadAsset(ctx, repo, path)
	}
	asset, body, err := rt.GetAsset(ctx, repo, path)
	if err != nil {
		return asset, nil, err
	}
	if guard, ok := rt.(spi.DownloadGuard); ok {
		if err := guard.CheckDownload(ctx, repo, asset); err != nil {
			body.Close()
			return asset, nil, err
		}
	}
	return asset, body, nil
}

func serveOpenedChart(w http.ResponseWriter, r *http.Request, asset domain.Asset, body io.Reader) error {
	headers := make(http.Header)
	etag := spi.SetAssetHeaders(headers, asset, spi.ServeAssetOptions{CacheControl: "private, no-store"})
	if spi.ETagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
		maps.Copy(w.Header(), headers)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	status, size := http.StatusOK, asset.SizeBytes
	if r.Method != http.MethodHead {
		br, ranged, satisfiable := spi.RequestByteRange(r, asset, etag)
		if ranged && !satisfiable {
			maps.Copy(w.Header(), headers)
			(spi.ServeAssetOptions{}).WriteUnsatisfiableRange(w, asset.SizeBytes)
			return nil
		}
		if ranged {
			if seeker, ok := body.(io.Seeker); ok {
				if _, err := seeker.Seek(br.Start, io.SeekStart); err != nil {
					return domain.StorageError("seek Helm chart range", err)
				}
			} else if _, err := io.CopyN(io.Discard, body, br.Start); err != nil {
				return domain.StorageError("read Helm chart range", err)
			}
			status, size = http.StatusPartialContent, br.Length()
			headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", br.Start, br.End, asset.SizeBytes))
		}
	}
	maps.Copy(w.Header(), headers)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.CopyN(w, body, size)
	}
	return nil
}

func resolveProxyChart(ctx context.Context, rt spi.Runtime, route parsedHelmRoute, candidate chartCandidate, expectedDigest string) error {
	chart := candidate.chart
	meta := ChartMeta{Name: route.chartName, Version: route.version}
	if chart.name != "" {
		meta.Name, meta.Version = chart.name, chart.version
	}
	opts := spi.ProxyCacheOptions{
		ContentType:    "application/gzip",
		ExpectedSHA256: expectedDigest,
		UpstreamPaths:  []string{route.cleanPath},
		MaxBytes:       maxChartArchiveBytes,
		InspectCoordinate: func(raw []byte) *spi.Coordinate {
			if meta, err := ExtractChartMeta(raw); err == nil {
				return buildCoord(meta)
			}
			return nil
		},
	}
	if meta.Name != "" && meta.Version != "" {
		opts.Coordinate = buildCoord(meta)
	}
	if route.filename != "" {
		opts.UpstreamPaths = append(opts.UpstreamPaths, route.filename)
	}
	if len(chart.references) > 0 {
		opts.UpstreamPaths = chart.references
		opts.Fetch = func(ctx context.Context, repo domain.Repository, reference string) (*spi.UpstreamResponse, error) {
			return fetchHelmUpstream(ctx, rt, repo, "index.yaml", spi.UpstreamFetchOptions{
				Reference: reference, ResourcePath: route.cleanPath,
			})
		}
	}
	asset, found, err := spi.ResolveProxyAsset(ctx, rt, candidate.repo, route.cleanPath, opts)
	if err != nil {
		var limitErr *http.MaxBytesError
		if errors.As(err, &limitErr) {
			return domain.UpstreamError("Helm upstream chart exceeds the compressed size limit", err)
		}
		return err
	}
	if !found {
		return domain.NotFound("helm chart not found")
	}
	if expectedDigest != "" && !strings.EqualFold(expectedDigest, asset.SHA256) {
		return refreshProxyChart(ctx, rt, candidate.repo, route.cleanPath, opts)
	}
	return nil
}

// A new index digest invalidates an otherwise fresh artifact cache entry.
// Fetch an unconditional replacement under the same routing policy and only
// publish the new bytes when they match the checksum declared by the index.
func refreshProxyChart(ctx context.Context, rt spi.Runtime, repo domain.Repository, assetPath string, opts spi.ProxyCacheOptions) error {
	return spi.WithRepositoryAssetLock(ctx, rt, repo, "helm-refresh:"+assetPath, func(ctx context.Context) error {
		cached, err := rt.HeadAsset(ctx, repo, assetPath)
		if err == nil && strings.EqualFold(cached.SHA256, opts.ExpectedSHA256) {
			return nil
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		up, err := spi.FetchProxyUpstream(assetPath, opts, func(ref string) (*spi.UpstreamResponse, error) {
			if opts.Fetch != nil {
				return opts.Fetch(ctx, repo, ref)
			}
			return fetchHelmUpstream(ctx, rt, repo, ref, spi.UpstreamFetchOptions{ResourcePath: assetPath})
		})
		if err != nil {
			return err
		}
		defer up.Body.Close()
		if up.StatusCode == http.StatusNotFound || up.StatusCode == http.StatusGone {
			return domain.NotFound("updated Helm chart not found upstream")
		}
		if up.StatusCode != http.StatusOK {
			return domain.UpstreamError("failed to refresh Helm chart", nil)
		}
		opts.InspectCoordinate = nil
		_, err = spi.StoreProxyResponse(ctx, rt, repo, assetPath, opts, up)
		return err
	})
}
