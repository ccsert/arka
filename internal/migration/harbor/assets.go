package harbor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/migration/sourcehttp"
	"github.com/ccsert/arka/internal/spi"
)

type repository struct {
	Name string `json:"name"`
}

type artifact struct {
	Digest string     `json:"digest"`
	Pushed *time.Time `json:"push_time"`
	Tags   []struct {
		Name   string     `json:"name"`
		Pushed *time.Time `json:"push_time"`
	} `json:"tags"`
	Accessories []struct {
		Digest  string     `json:"digest"`
		Created *time.Time `json:"creation_time"`
	} `json:"accessories"`
}

type descriptor struct {
	Digest    string `json:"digest"`
	Size      *int64 `json:"size"`
	MediaType string `json:"mediaType"`
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Blobs         []descriptor `json:"blobs"`
	Manifests     []descriptor `json:"manifests"`
	Subject       *descriptor  `json:"subject"`
}

type imageInventory struct {
	driver         *Driver
	source         domain.MigrationSource
	endpoint, path string
	token          string
	assets         map[string]spi.RemoteAsset
	seenArtifacts  map[string]bool
}

func (d *Driver) ListAssets(ctx context.Context, src domain.MigrationSource, project, cursor string) (spi.RemoteAssetPage, error) {
	return d.ListAssetsSince(ctx, src, project, cursor, nil)
}

func (d *Driver) ListAssetsSince(ctx context.Context, src domain.MigrationSource, project, cursor string, since *time.Time) (spi.RemoteAssetPage, error) {
	if cursor != "" || !segment(project) {
		return spi.RemoteAssetPage{}, domain.InvalidInput("invalid Harbor project or inventory cursor")
	}
	_, base, err := sourceBase(src)
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	assets := make(map[string]spi.RemoteAsset)
	seen := make(map[string]bool)
	endpoint := base + "/api/v2.0/projects/" + url.PathEscape(project) + "/repositories"
	err = walkPages(ctx, d, src, endpoint, nil, func(row repository) error {
		image, ok := strings.CutPrefix(row.Name, project+"/")
		if !ok || !sourcehttp.ValidPath(image) || seen[image] {
			return domain.UpstreamError("invalid or repeated Harbor repository in project inventory", nil)
		}
		seen[image] = true
		inventory := imageInventory{
			driver: d, source: src, assets: assets, seenArtifacts: make(map[string]bool),
			endpoint: base + "/v2/" + sourcehttp.EscapePath(row.Name), path: "v2/" + image,
		}
		query := url.Values{"with_tag": {"true"}, "with_accessory": {"true"}}
		return walkPages(ctx, d, src, artifactEndpoint(base, project, image), query, func(row artifact) error {
			return inventory.addArtifact(ctx, row, since)
		})
	})
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}

	// A project is one Arka repository. Emit each shared blob once, across
	// all Harbor repositories and API pages. Do not download layers to list them.
	paths := make([]string, 0, len(assets))
	for p := range assets {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	page := spi.RemoteAssetPage{Items: make([]spi.RemoteAsset, 0, len(paths))}
	for _, p := range paths {
		page.Items = append(page.Items, assets[p])
	}
	return page, nil
}

func (s *imageInventory) addArtifact(ctx context.Context, row artifact, since *time.Time) error {
	if s.seenArtifacts[row.Digest] || !validDigest(row.Digest) {
		return domain.UpstreamError("invalid or repeated Harbor artifact digest", nil)
	}
	s.seenArtifacts[row.Digest] = true
	changed := sourcehttp.Includes(since, row.Pushed)
	if changed {
		if _, err := s.addManifest(ctx, row.Digest, row.Pushed, 0); err != nil {
			return err
		}
	}
	for _, tag := range row.Tags {
		if !changed && !sourcehttp.Includes(since, tag.Pushed) {
			continue
		}
		if !segment(tag.Name) || strings.Contains(tag.Name, ":") {
			return domain.UpstreamError("invalid Harbor tag name", nil)
		}
		asset, err := s.addManifest(ctx, row.Digest, row.Pushed, 0)
		if err != nil {
			return err
		}
		asset.Path = s.path + "/manifests/" + tag.Name
		if tag.Pushed != nil && (asset.ModifiedAt == nil || tag.Pushed.After(*asset.ModifiedAt)) {
			asset.ModifiedAt = tag.Pushed
		}
		if existing, ok := s.assets[asset.Path]; ok && existing.SHA256 != asset.SHA256 {
			return domain.UpstreamError("Harbor tag changed during inventory enumeration", nil)
		}
		if err := s.record(asset); err != nil {
			return err
		}
	}
	for _, accessory := range row.Accessories {
		if changed || sourcehttp.Includes(since, accessory.Created) {
			if _, err := s.addManifest(ctx, accessory.Digest, accessory.Created, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

const (
	maxManifestBytes = 16 << 20
	maxManifestDepth = 32
	maxInventorySize = 1_000_000
)

func (s *imageInventory) record(a spi.RemoteAsset) error {
	if len(s.assets) >= maxInventorySize {
		return domain.UpstreamError("Harbor asset inventory exceeded the size limit", nil)
	}
	s.assets[a.Path] = a
	return nil
}

func validDigest(digest string) bool {
	return strings.HasPrefix(digest, "sha256:") && sourcehttp.SHA256Hex(strings.TrimPrefix(digest, "sha256:"))
}

func (s *imageInventory) addManifest(ctx context.Context, digest string, modified *time.Time, depth int) (spi.RemoteAsset, error) {
	if !validDigest(digest) || depth > maxManifestDepth {
		return spi.RemoteAsset{}, domain.UpstreamError("invalid or excessively nested Harbor manifest reference", nil)
	}
	path := s.path + "/manifests/" + digest
	if cached, found := s.assets[path]; found {
		return cached, nil
	}
	endpoint := s.endpoint + "/manifests/" + digest
	a, doc, err := s.readManifest(ctx, endpoint, digest)
	if err != nil {
		return spi.RemoteAsset{}, err
	}
	a.Path, a.ModifiedAt = path, modified
	if err := s.record(a); err != nil {
		return spi.RemoteAsset{}, err
	}
	if doc.Config != nil {
		if err := s.addBlob(*doc.Config, modified); err != nil {
			return spi.RemoteAsset{}, err
		}
	}
	for _, group := range [][]descriptor{doc.Layers, doc.Blobs} {
		for _, layer := range group {
			if err := s.addBlob(layer, modified); err != nil {
				return spi.RemoteAsset{}, err
			}
		}
	}
	for _, child := range doc.Manifests {
		if _, err := s.addManifest(ctx, child.Digest, modified, depth+1); err != nil {
			return spi.RemoteAsset{}, err
		}
	}
	if doc.Subject != nil {
		if _, err := s.addManifest(ctx, doc.Subject.Digest, modified, depth+1); err != nil {
			return spi.RemoteAsset{}, err
		}
	}
	return a, nil
}

func (s *imageInventory) readManifest(ctx context.Context, endpoint, digest string) (spi.RemoteAsset, manifest, error) {
	resp, token, err := s.driver.pull(ctx, s.source, s.driver.api, endpoint, manifestAccept, s.token)
	if err != nil {
		return spi.RemoteAsset{}, manifest{}, err
	}
	s.token = token
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil || len(raw) > maxManifestBytes {
		return spi.RemoteAsset{}, manifest{}, domain.UpstreamError("could not read a complete Harbor manifest within the size limit", err)
	}
	actual := fmt.Sprintf("%x", sha256.Sum256(raw))
	if "sha256:"+actual != digest {
		return spi.RemoteAsset{}, manifest{}, domain.ChecksumMismatch("Harbor manifest bytes do not match the inventory digest")
	}
	var doc manifest
	if json.Unmarshal(raw, &doc) != nil || (doc.SchemaVersion != 2 && doc.MediaType != "application/vnd.oci.artifact.manifest.v1+json") {
		return spi.RemoteAsset{}, manifest{}, domain.UpstreamError("invalid or unsupported Harbor manifest", nil)
	}
	contentType := doc.MediaType
	if contentType == "" {
		contentType = resp.Header.Get("Content-Type")
	}
	return spi.RemoteAsset{
		SourceFormat: "oci", DownloadURL: endpoint, SHA256: actual, ContentType: contentType,
		SizeBytes: int64(len(raw)), SizeKnown: true,
	}, doc, nil
}

func (s *imageInventory) addBlob(blob descriptor, modified *time.Time) error {
	if !validDigest(blob.Digest) || (blob.Size != nil && *blob.Size < 0) {
		return domain.UpstreamError("invalid Harbor blob descriptor", nil)
	}
	hex := strings.TrimPrefix(blob.Digest, "sha256:")
	path := "blobs/" + hex
	if existing, exists := s.assets[path]; exists {
		if existing.SizeKnown && blob.Size != nil && existing.SizeBytes != *blob.Size {
			return domain.UpstreamError("conflicting Harbor blob sizes for one digest", nil)
		}
		return nil
	}
	a := spi.RemoteAsset{
		Path: path, SourceFormat: "oci", DownloadURL: s.endpoint + "/blobs/" + blob.Digest,
		SHA256: hex, ContentType: blob.MediaType, ModifiedAt: modified,
	}
	if blob.Size != nil {
		a.SizeBytes, a.SizeKnown = *blob.Size, true
	}
	return s.record(a)
}
