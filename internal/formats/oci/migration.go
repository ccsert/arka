package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	clean, _, err := d.ParsePath(remote.Path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if rest, ok := strings.CutPrefix(clean, "v2/"); ok {
		route, err := parseV2Route(rest)
		if err != nil {
			return spi.MigrationAssetPlan{}, err
		}
		switch route.kind {
		case routeBlobs:
			digest, valid := parseSHA256Digest(route.ref)
			if !valid {
				return spi.MigrationAssetPlan{}, domain.InvalidInput("invalid OCI migration blob digest")
			}
			return spi.MigrationAssetPlan{TargetPath: "blobs/" + digest}, nil
		case routeManifests:
			if digest, valid := parseSHA256Digest(route.ref); valid {
				clean = namedManifestDigestPath(route.imageName, digest)
				break
			}
			if !tagNameRe.MatchString(route.ref) {
				return spi.MigrationAssetPlan{}, domain.InvalidInput("invalid OCI migration manifest reference")
			}
			clean = "manifests/tags/" + route.imageName + "/" + route.ref
		case routeTagsList:
			return spi.MigrationAssetPlan{SkipGenerated: true}, nil
		default:
			return spi.MigrationAssetPlan{}, domain.InvalidInput("unsupported OCI migration route")
		}
	}
	plan := spi.MigrationAssetPlan{TargetPath: clean}
	key, ok := parseManifestKey(clean)
	if !ok {
		return plan, nil
	}
	switch key.kind {
	case deletedDigestSuffix:
		plan.SkipGenerated = true
	case namedManifestPrefix:
		plan.DerivedPaths = []string{publishedManifestDigestPath(key.image, key.digest)}
	case tagManifestPrefix:
		if digest, valid := parseSHA256Digest("sha256:" + remote.SHA256); valid {
			alias := namedManifestDigestPath(key.image, digest)
			plan.DerivedPaths = []string{alias, globalManifestPrefix + digest}
			plan.DigestAliases = []string{alias}
		}
	}
	return plan, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: relPath})
	if err != nil {
		return domain.Asset{}, err
	}
	if plan.SkipGenerated {
		return domain.Asset{}, domain.InvalidInput("cannot import generated OCI metadata")
	}
	req := spi.PutAssetRequest{
		Repository: repo, RelPath: plan.TargetPath, ContentType: contentType, Body: body, ExpectedSHA256: expectedSHA256,
	}
	if !strings.HasPrefix(plan.TargetPath, "manifests/") {
		if req.ContentType == "" {
			req.ContentType = "application/octet-stream"
		}
		if blobDigest, ok := strings.CutPrefix(plan.TargetPath, "blobs/"); ok && sha256HexRe.MatchString(blobDigest) {
			if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, blobDigest) {
				return domain.Asset{}, domain.ChecksumMismatch("OCI blob digest does not match the source checksum")
			}
			req.ExpectedSHA256 = blobDigest
		}
		return rt.PutAsset(ctx, req)
	}

	raw, err := readManifest(body)
	if err != nil {
		return domain.Asset{}, err
	}
	var doc struct {
		MediaType string `json:"mediaType"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return domain.Asset{}, domain.InvalidInput("invalid OCI manifest")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, digest) {
		return domain.Asset{}, domain.ChecksumMismatch("OCI manifest source checksum mismatch")
	}
	switch {
	case doc.MediaType != "":
		req.ContentType = doc.MediaType
	case !strings.HasPrefix(contentType, "application/vnd."):
		req.ContentType = "application/vnd.oci.image.manifest.v1+json"
	}
	req.ExpectedSHA256 = digest
	req.Body = bytes.NewReader(raw)

	key, ok := parseManifestKey(plan.TargetPath)
	if !ok || key.kind == deletedDigestSuffix {
		return domain.Asset{}, domain.InvalidInput("invalid OCI manifest path")
	}
	if key.digest != "" && key.digest != digest {
		return domain.Asset{}, domain.ChecksumMismatch("OCI manifest digest path mismatch")
	}
	switch key.kind {
	case tagManifestPrefix:
		alias := req
		alias.RelPath = namedManifestDigestPath(key.image, digest)
		alias.Coordinate = buildCoord(key.image, "sha256:"+digest)
		// A matching record at this compatibility path can also satisfy a
		// later digest-only migration without calling the importer.
		alias.ContentType = strings.TrimSuffix(req.ContentType, tagAliasMediaParameter)
		alias.Body = bytes.NewReader(raw)
		// Older named keys may represent independent releases. Keep their provenance,
		// including when a cutover has to repair an inconsistent stored alias.
		existing, err := rt.HeadAsset(ctx, repo, alias.RelPath)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Asset{}, err
		}
		if err != nil || existing.SHA256 != digest || existing.SizeBytes != int64(len(raw)) {
			if _, err := rt.PutAsset(ctx, alias); err != nil {
				return domain.Asset{}, err
			}
		}
		req.Coordinate = buildCoord(key.image, key.ref)
	case namedManifestPrefix, publishedDigestSuffix, tagAliasSegment:
		req.Coordinate = buildCoord(key.image, key.ref)
	}
	req.ContentType = strings.TrimSuffix(req.ContentType, tagAliasMediaParameter)
	return rt.PutAsset(ctx, req)
}
