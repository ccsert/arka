package maven

import (
	"bytes"
	"context"
	"path"
	"sort"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ReindexableFormat = (*Driver)(nil)

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("Maven metadata reindex requires a hosted repository")
	}
	groups := make(map[string][]domain.Asset)
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, "", func(a domain.Asset) error {
		clean, coord, err := d.ParsePath(a.Path)
		if err == nil && coord != nil {
			prefix := path.Dir(path.Dir(clean))
			groups[prefix] = append(groups[prefix], a)
		}
		return nil
	})
	if err != nil {
		return spi.ReindexResult{}, err
	}

	prefixes := make([]string, 0, len(groups))
	for prefix := range groups {
		prefixes = append(prefixes, prefix)
	}
	sort.Strings(prefixes)
	var result spi.ReindexResult
	for _, prefix := range prefixes {
		metaPath := prefix + "/maven-metadata.xml"
		group, name, _, ok := parseMetadataGAV(metaPath)
		if !ok {
			continue
		}
		metadata := GenerateMavenMetadata(group, name, groups[prefix])
		xml, err := MarshalMavenMetadata(metadata)
		if err != nil {
			return result, err
		}
		var saved domain.Asset
		if spi.IsMigrationReindex(ctx) {
			saved, err = rt.HeadAsset(ctx, repo, metaPath)
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return result, err
			}
		}
		if saved.Path == "" {
			saved, err = rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: metaPath,
				ContentType: "application/xml", Body: bytes.NewReader(xml)})
			if err != nil {
				return result, err
			}
		}
		for _, algo := range []string{"md5", "sha1", "sha256"} {
			sidecar := metaPath + "." + algo
			if spi.IsMigrationReindex(ctx) {
				_, err := rt.HeadAsset(ctx, repo, sidecar)
				if err == nil {
					continue
				}
				if !domain.IsCode(err, domain.ErrCodeNotFound) {
					return result, err
				}
			}
			sum := checksumForAlgo(saved, algo)
			if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: sidecar,
				ContentType: "text/plain", Body: bytes.NewBufferString(sum)}); err != nil {
				return result, err
			}
		}

		result.ArtifactsIndexed += int64(len(metadata.Versioning.Versions))
		result.MetadataUpdated++
	}
	return result, nil
}
