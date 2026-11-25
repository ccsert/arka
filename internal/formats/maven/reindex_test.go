package maven

import (
	"context"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestReindexHostedMetadataAndChecksums(t *testing.T) {
	ctx := context.Background()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	rt := newMockMavenRuntime()
	const metaPath = "com/acme/demo/maven-metadata.xml"
	for _, path := range []string{"com/acme/demo/1.0/demo-1.0.jar", "com/acme/demo/2.0-SNAPSHOT/demo-2.0-20260101.000000-1.jar"} {
		rt.putWithTime(repo, path, "application/java-archive", []byte("jar"), time.Unix(1_800_000_000, 0))
	}
	rt.putWithTime(repo, metaPath, "application/xml", []byte("stale"), time.Now())
	rt.putWithTime(repo, metaPath+".sha1", "text/plain", []byte("stale"), time.Now())
	rt.putWithTime(repo, "com/acme/demo/3.0/demo-3.0.jar.sha1", "text/plain", []byte("no binary"), time.Now())
	result, err := New().ReindexRepository(ctx, rt, repo)
	if err != nil || result.MetadataUpdated != 1 || result.ArtifactsIndexed != 2 {
		t.Fatalf("reindex: %+v, %v", result, err)
	}
	asset, rc, err := rt.GetAsset(ctx, repo, metaPath)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseMavenMetadata(raw)
	if err != nil || !reflect.DeepEqual(doc.Versioning.Versions, []string{"1.0", "2.0-SNAPSHOT"}) || doc.Versioning.Release != "1.0" {
		t.Fatalf("metadata: %s, %v", raw, err)
	}
	for _, algo := range []string{"md5", "sha1", "sha256"} {
		_, rc, err := rt.GetAsset(ctx, repo, metaPath+"."+algo)
		if err != nil {
			t.Fatal(err)
		}
		sum, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || string(sum) != checksumForAlgo(asset, algo) {
			t.Fatalf("%s checksum: %q, %v", algo, sum, err)
		}
	}
}
