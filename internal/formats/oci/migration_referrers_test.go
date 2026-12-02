package oci

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestMigrationImportsReferrersByTagAndDigest(t *testing.T) {
	const image = "team/app"
	const artifactType = "application/vnd.example.sbom+json"
	subject := strings.Repeat("a", 64)
	raw := fmt.Sprintf(`{"schemaVersion":2,"subject":{"mediaType":%q,"digest":"sha256:%s","size":0},"artifactType":%q}`,
		defaultManifestContentType, subject, artifactType)
	digest := sha256Hex([]byte(raw))
	for _, reference := range []string{"sbom", "sha256:" + digest} {
		t.Run(reference, func(t *testing.T) {
			d, rt := New(), newMockRuntime()
			repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
			path := "v2/" + image + "/manifests/" + reference
			if _, err := d.ImportAsset(t.Context(), rt, repo, path, defaultManifestContentType, strings.NewReader(raw), digest); err != nil {
				t.Fatal(err)
			}
			entry, err := rt.HeadAsset(t.Context(), repo, referrerKey(image, subject, digest))
			if err != nil {
				t.Fatalf("referrer entry was not persisted: %v", err)
			}
			plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: entry.Path, SHA256: entry.SHA256})
			if err != nil || !plan.SkipGenerated {
				t.Fatalf("expected the persisted metadata to be skipped: %+v, %v", plan, err)
			}

			w := serveTestV2(d, rt, repo, "GET", image+"/referrers/sha256:"+subject, nil)
			var index referrersIndex
			if err := json.Unmarshal(w.Body.Bytes(), &index); w.Code != http.StatusOK || err != nil ||
				len(index.Manifests) != 1 || index.Manifests[0].Digest != "sha256:"+digest || index.Manifests[0].ArtifactType != artifactType {
				t.Fatalf("imported manifest not discoverable: %d %s (%v)", w.Code, w.Body, err)
			}
		})
	}
}
