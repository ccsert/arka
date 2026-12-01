package helm

import (
	"bytes"
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ReindexableFormat = (*Driver)(nil)

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("Helm metadata reindex requires a hosted repository")
	}
	rev := spi.NewMetadataRevision(repo, helmIndexRevision)
	rev.Repository(repo)
	charts, err := chartInventory(ctx, rt, spi.MaintenanceMetadataMember(repo), rev)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	entries, err := d.collectHostedEntries(ctx, repo, rt, charts, false)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "index.yaml",
		ContentType: "application/yaml", UpstreamETag: rev.Key(), Body: bytes.NewReader(renderIndexYAML(entries))})
	if err != nil {
		return spi.ReindexResult{}, err
	}
	result := spi.ReindexResult{MetadataUpdated: 1}
	for _, charts := range entries {
		result.ArtifactsIndexed += int64(len(charts))
	}
	return result, nil
}
