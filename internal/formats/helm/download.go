package helm

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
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

func lookupProxyIndex(ctx context.Context, rt spi.Runtime, member spi.MetadataMember) (domain.Asset, error) {
	ctx = spi.ProtocolAssetContext(ctx, rt, member.Repository, "index.yaml")
	return member.Lookup(ctx, rt, "index.yaml", spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/x-yaml", MaxBytes: maxIndexBytes,
	})
}

func (d *Driver) readProxyIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset) (proxyIndex, error) {
	key := repo.ID.String() + ":" + asset.SHA256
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
				chart := proxyChart{name: name, version: entry.Version, digest: chartDigest(entry.Digest), references: entry.URLs}
				localPath := "charts/" + name + "-" + entry.Version + ".tgz"
				if _, exists := index.charts[localPath]; !exists {
					index.charts[localPath] = chart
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

	ctx := r.Context()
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
	asset, err := spi.CheckDownloadAllowed(ctx, rt, repo, route.cleanPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if expectedDigest != "" && !strings.EqualFold(expectedDigest, asset.SHA256) {
		return asset, domain.ChecksumMismatch("Helm chart differs from the selected index entry")
	}
	return asset, spi.ServeAsset(w, r, rt, repo, route.cleanPath, spi.ServeAssetOptions{AllowPresignRedirect: true})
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
		UpstreamPaths:  []string{route.cleanPath, route.filename},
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
	if len(chart.references) > 0 {
		opts.UpstreamPaths = chart.references
		opts.Fetch = func(ctx context.Context, repo domain.Repository, reference string) (*spi.UpstreamResponse, error) {
			return spi.FetchPackageUpstream(ctx, rt, repo, "index.yaml", spi.UpstreamFetchOptions{
				Reference: reference, ResourcePath: route.cleanPath,
			})
		}
	}
	_, found, err := spi.ResolveProxyAsset(ctx, rt, candidate.repo, route.cleanPath, opts)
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
	return nil
}
