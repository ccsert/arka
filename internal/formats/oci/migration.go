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
		if image, _, derived := strings.Cut(rest, "/_referrers/"); derived && isValidImageName(image) {
			return spi.MigrationAssetPlan{SkipGenerated: true}, nil
		}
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
			return spi.MigrationAssetPlan{TargetPath: "blobs/" + digest, CopyVerifiedBlob: true}, nil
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
	blob, isBlob := strings.CutPrefix(clean, "blobs/")
	plan := spi.MigrationAssetPlan{TargetPath: clean, CopyVerifiedBlob: isBlob && sha256HexRe.MatchString(blob)}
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
			alias := tagAliasPath(key.image, digest)
			plan.DerivedPaths = []string{alias, namedManifestDigestPath(key.image, digest), globalManifestPrefix + digest}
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
		MediaType string          `json:"mediaType"`
		Subject   json.RawMessage `json:"subject"`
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
		req.ContentType = defaultManifestContentType
	}
	req.ContentType = manifestContentType(req.ContentType)
	req.ExpectedSHA256 = digest
	req.Body = bytes.NewReader(raw)

	key, ok := parseManifestKey(plan.TargetPath)
	if !ok || key.kind == deletedDigestSuffix {
		return domain.Asset{}, domain.InvalidInput("invalid OCI manifest path")
	}
	if key.digest != "" && key.digest != digest {
		return domain.Asset{}, domain.ChecksumMismatch("OCI manifest digest path mismatch")
	}
	// Legacy global digest paths carry no image namespace. The named
	// copies, when imported, publish their respective referrers entries.
	if len(doc.Subject) == 0 || key.image == "" {
		return storeMigratedManifest(ctx, rt, req, key, raw, false)
	}
	subject, descriptor, err := describeReferrer(raw, req.ContentType, digest)
	if err != nil {
		return domain.Asset{}, err
	}
	var asset domain.Asset
	err = domain.Publish(ctx, rt, repo.ID, func(ctx context.Context) error {
		var err error
		asset, err = storeMigratedManifest(ctx, rt, req, key, raw, subject != "")
		if err != nil {
			return err
		}
		return putReferrer(ctx, rt, repo, key.image, subject, descriptor)
	})
	if err != nil {
		return domain.Asset{}, err
	}
	return asset, nil
}

func storeMigratedManifest(ctx context.Context, rt spi.Runtime, req spi.PutAssetRequest, key manifestKey, raw []byte, attachment bool) (domain.Asset, error) {
	repo, digest := req.Repository, req.ExpectedSHA256
	switch key.kind {
	case tagManifestPrefix:
		alias := req
		alias.RelPath = tagAliasPath(key.image, digest)
		alias.Coordinate = buildCoord(key.image, "sha256:"+digest)
		alias.Body = bytes.NewReader(raw)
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
		if attachment {
			req.Coordinate.RoleOverride = spi.Evidence
		}
	case namedManifestPrefix, publishedDigestSuffix, tagAliasSegment:
		req.Coordinate = buildCoord(key.image, key.ref)
	}
	return rt.PutAsset(ctx, req)
}
