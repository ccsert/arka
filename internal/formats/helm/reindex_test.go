package helm

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestReindexHostedChartIndex(t *testing.T) {
	ctx := context.Background()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	rt := newMockRuntime()
	chart := buildChartTgz(t, "widget", "apiVersion: v2\nname: widget\nversion: 1.2.3\ndescription: test chart\n")
	asset, err := New().ImportAsset(ctx, rt, repo, "charts/widget-1.2.3.tgz", "application/gzip", bytes.NewReader(chart), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "index.yaml", Body: bytes.NewBufferString("stale")}); err != nil {
		t.Fatal(err)
	}
	result, err := New().ReindexRepository(ctx, rt, repo)
	if err != nil || result.MetadataUpdated != 1 || result.ArtifactsIndexed != 1 {
		t.Fatalf("reindex: %+v, %v", result, err)
	}
	_, rc, err := rt.GetAsset(ctx, repo, "index.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	items := parseIndexYAML(raw)["widget"]
	if len(items) != 1 || items[0].Version != "1.2.3" || items[0].Digest != asset.SHA256 ||
		len(items[0].URLs) != 1 || items[0].URLs[0] != asset.Path || items[0].Description != "test chart" {
		t.Fatalf("unexpected index: %s", raw)
	}
}
