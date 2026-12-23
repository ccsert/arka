package oci

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestDependencyInventoryLimitsAndBatching(t *testing.T) {
	root := domain.Asset{Path: tagManifestPrefix + "demo/latest", SHA256: strings.Repeat("a", 64)}
	var chunks int
	descriptors := make([]string, 0, previewObjects+1)
	for i := 0; i <= previewObjects; i++ {
		descriptors = append(descriptors, fmt.Sprintf(`{"digest":"sha256:%064x"}`, i))
	}
	source := spi.ReferenceSource{Preview: true,
		List: func(string, int) ([]domain.Asset, error) { return nil, nil },
		Objects: func(paths []string) (map[string]domain.Asset, error) {
			chunks++
			if len(paths) > 512 {
				t.Fatal("unbounded read", len(paths))
			}
			result := map[string]domain.Asset{}
			for _, path := range paths {
				result[path] = domain.Asset{SHA256: strings.TrimPrefix(path, "blobs/"), BlobID: domain.NewBlobID()}
			}
			return result, nil
		}}
	inspect := func(count int) domain.ReferenceGraph {
		chunks = 0
		source.Read = func(domain.Asset) ([]byte, error) {
			return []byte(`{"schemaVersion":2,"layers":[` + strings.Join(descriptors[:count], ",") + `]}`), nil
		}
		result, _, err := New().InspectReferenceGraph([]domain.Asset{root}, source)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := inspect(1025); !result.Complete || result.Layers != 1025 || chunks != 3 || result.Topology == nil || !result.Topology.Truncated || len(result.Topology.Nodes) != maxViewNodes {
		t.Fatal(result, chunks)
	}
	if result := inspect(previewObjects + 1); result.Complete || chunks != 0 {
		t.Fatal(result, chunks)
	}
	source.Preview = false
	source.Lookup = func(path string) (domain.Asset, error) { return root, nil }
	if result := inspect(previewObjects + 1); !result.Complete || chunks != 5 {
		t.Fatal(result, chunks)
	}
}

func TestDependencyInventoryScopesAndDeduplicates(t *testing.T) {
	digest := strings.Repeat("b", 64)
	root := domain.Asset{Path: tagManifestPrefix + "demo/latest", SHA256: strings.Repeat("a", 64)}
	child := domain.Asset{Path: globalManifestPrefix + digest, SHA256: digest}
	masked := true
	source := spi.ReferenceSource{Preview: true,
		List: func(string, int) ([]domain.Asset, error) { return nil, nil },
		Lookup: func(path string) (domain.Asset, error) {
			if path == child.Path || path == tagAliasPath("different", digest) {
				return child, nil
			}
			if masked && path == namedManifestDigestPath("demo", digest)+deletedDigestSuffix {
				return domain.Asset{Path: path}, nil
			}
			return domain.Asset{}, domain.NotFound("missing")
		},
		Read: func(a domain.Asset) ([]byte, error) {
			if a.Path == root.Path {
				return []byte(fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":"sha256:%s"},{"digest":"sha256:%s"}]}`, digest, digest)), nil
			}
			return []byte(fmt.Sprintf(`{"schemaVersion":2,"subject":{"digest":"sha256:%s"}}`, root.SHA256)), nil
		}}
	check := func() domain.ReferenceGraph {
		result, _, err := New().InspectReferenceGraph([]domain.Asset{root}, source)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := check(); result.Complete || result.Missing != 1 || result.FirstMissing != "sha256:"+digest {
		t.Fatal(result)
	}
	masked = false
	if result := check(); !result.Complete || result.Manifests != 2 || result.Referrers != 1 {
		t.Fatal(result)
	}
}
