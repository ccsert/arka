package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestMigrationParityEvidence(t *testing.T) {
	const path = "archive.bin"
	const good = "good"
	const sameSize = "evil"
	for _, test := range []struct {
		name          string
		remote        spi.RemoteAsset
		body          string
		missingPage   bool
		dropTarget    bool
		corruptTarget bool
		code          MigrationParityCode
		byteMatches   int64
	}{
		{name: "same size different bytes", body: sameSize, code: parityDigestMismatch},
		{name: "matching bytes without checksum", body: good, byteMatches: 1},
		{name: "matching bytes with malformed checksum", remote: spi.RemoteAsset{SHA256: "invalid"}, body: good, byteMatches: 1},
		{name: "supported legacy checksum", remote: spi.RemoteAsset{SHA256: "invalid", SHA1: "fc19318dd13128ce14344d066510a982269c241b"}},
		{name: "unreadable source bytes", code: parityByteReadFailed},
		{name: "unreadable target bytes", body: good, dropTarget: true, code: parityByteReadFailed},
		{name: "target stream looks like source but differs from blob record", body: sameSize, corruptTarget: true, code: parityByteReadFailed},
		{name: "missing digest and no byte proof at size limit", remote: spi.RemoteAsset{SizeBytes: maxShadowReadBytes + 1}, code: parityDigestMissing},
		{name: "missing continuation page", body: good, missingPage: true, byteMatches: 1, code: parityInventoryIncomplete},
	} {
		t.Run(test.name, func(t *testing.T) {
			remote := test.remote
			remote.Path = path
			if remote.SizeBytes == 0 {
				remote.SizeBytes = int64(len(good))
			}
			driver := &stubMigrationDriver{
				repos:        []spi.RemoteRepository{{Name: "legacy", Format: "raw", Type: "hosted"}},
				pagesByToken: map[string]spi.RemoteAssetPage{"": {Items: []spi.RemoteAsset{remote}}},
				payloads:     make(map[string][]byte),
			}
			if test.body != "" {
				driver.payloads[path] = []byte(test.body)
			}
			if test.missingPage {
				driver.pagesByToken[""] = spi.RemoteAssetPage{Items: []spi.RemoteAsset{remote}, ContinuationToken: "broken"}
				driver.pagesByToken["broken"] = spi.RemoteAssetPage{InventoryMissing: true}
			}
			k, _, admin, source := newWorkflowTestEnv(t, driver)
			target, err := k.CreateRepository(t.Context(), admin, CreateRepositoryInput{Name: "target", Format: "raw", Type: domain.RepoTypeHosted})
			if err != nil {
				t.Fatal(err)
			}
			asset, err := k.PutAsset(t.Context(), spi.PutAssetRequest{Repository: target, RelPath: path, Body: bytes.NewBufferString(good)})
			if err != nil {
				t.Fatal(err)
			}
			if test.dropTarget {
				store, err := k.blobStoreForPool(t.Context(), target.PoolID)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.Delete(t.Context(), asset.SHA256); err != nil {
					t.Fatal(err)
				}
			}

			if test.corruptTarget {
				blobs, err := k.blobStoreForPool(t.Context(), target.PoolID)
				if err != nil {
					t.Fatal(err)
				}
				k.poolCache[target.PoolID] = k.cacheBlobStore(migrationCorruptBlobStore{BlobStore: blobs, body: sameSize}, time.Time{})
			}

			result, err := k.VerifyMigrationParity(t.Context(), admin, source.ID, VerifyMigrationInput{
				SourceRepoName: "legacy", TargetRepoID: target.ID,
			})
			if err != nil || result.ReadyForCutover != (test.code == "") || result.ByteVerifiedCount != test.byteMatches {
				t.Fatalf("parity = %+v, err = %v", result, err)
			}
			if test.code == "" {
				if len(result.Blockers) != 0 || result.Matched != 1 {
					t.Fatalf("matched report = %+v", result)
				}
				return
			}
			if len(result.Blockers) != 1 || result.Blockers[0].Code != test.code || result.Blockers[0].Count != 1 || result.Blockers[0].Detail == "" {
				t.Fatalf("blockers = %+v, want one %q", result.Blockers, test.code)
			}
			if test.code == parityDigestMismatch && (result.Matched != 0 || result.ChecksumMismatchCount != 1) {
				t.Fatalf("same-size mismatch = %+v", result)
			}
			if test.missingPage && (result.ExtraInArkaCount != 0 || result.VerifiedAt.IsZero()) {
				t.Fatalf("partial inventory status = %+v", result)
			}
		})
	}
}

func TestMigrationCutoverReconcilesAssetWithoutSourceDigest(t *testing.T) {
	ctx := t.Context()
	const path = "archive.bin"
	remote := spi.RemoteAsset{Path: path, SizeBytes: 4}
	driver := &stubMigrationDriver{payloads: map[string][]byte{path: []byte("good")}}
	k, store, admin, source := newWorkflowTestEnv(t, driver)
	target, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{Name: "target", Format: "raw", Type: domain.RepoTypeHosted})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: target, RelPath: path, Body: bytes.NewBufferString("evil")}); err != nil {
		t.Fatal(err)
	}
	format, _ := k.formats.Get(target.Format)
	plan, err := planMigrationAsset(format, remote)
	if err != nil {
		t.Fatal(err)
	}
	reconcile := func() (*domain.Asset, error) {
		result, skipped, err := k.reconcileCutoverAsset(ctx, source, target, driver, format, remote, plannedImport{plan: plan},
			&migrationPageInventory{repo: target.ID, assets: make(map[string]domain.Asset)})
		if skipped {
			t.Error("source asset was unexpectedly skipped as generated metadata")
		}
		return result, err
	}
	asset, err := reconcile()
	if err != nil || asset == nil || asset.SHA256 != sha256Hex([]byte("good")) {
		t.Fatalf("repair = %+v, %v", asset, err)
	}
	asset, err = reconcile()
	if err != nil || asset != nil {
		t.Fatalf("second pass should reuse matching bytes: %+v, %v", asset, err)
	}
	stored, err := store.GetAssetByPath(ctx, target.ID, path)
	if err != nil || stored.SHA256 != sha256Hex([]byte("good")) {
		t.Fatalf("persisted asset = %+v, %v", stored, err)
	}
}

type migrationZeroReader struct{}

func (migrationZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

type migrationStreamDriver struct {
	spi.MigrationSourceDriver
	reader io.Reader
}

func (d migrationStreamDriver) DownloadAsset(context.Context, domain.MigrationSource, spi.RemoteAsset) (io.ReadCloser, string, error) {
	return io.NopCloser(d.reader), "", nil
}

func TestMigrationSourceReadEvidence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      io.Reader
		size      int64
		sizeKnown bool
		wantSize  int64
		code      MigrationParityCode
	}{
		{"exact limit", io.LimitReader(migrationZeroReader{}, maxShadowReadBytes), maxShadowReadBytes, true, maxShadowReadBytes, ""},
		{"past limit with no declared size", io.LimitReader(migrationZeroReader{}, maxShadowReadBytes+1), 0, false, 0, parityDigestMissing},
		{"premature read error", io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF)), 0, false, 0, parityByteReadFailed},
		{"short complete stream", strings.NewReader("abc"), 4, true, 0, parityByteReadFailed},
		{"declared zero, non-empty stream", strings.NewReader("abc"), 0, true, 0, parityByteReadFailed},
		{"declared zero, empty stream", strings.NewReader(""), 0, true, 0, ""},
		{"unknown size, non-empty stream", strings.NewReader("abc"), 0, false, 3, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver := migrationStreamDriver{reader: tc.body}
			got, blocker := readMigrationSourceDigest(t.Context(), driver, domain.MigrationSource{}, spi.RemoteAsset{Path: "asset", SizeBytes: tc.size, SizeKnown: tc.sizeKnown})
			if tc.code == "" {
				if blocker != nil || got.size != tc.wantSize || got.sha256 == "" {
					t.Fatalf("digest=%+v blocker=%+v", got, blocker)
				}
			} else if blocker == nil || blocker.Code != tc.code || blocker.Path != "asset" {
				t.Fatalf("blocker=%+v want %q", blocker, tc.code)
			}
		})
	}
}

type migrationPageDriver struct {
	spi.MigrationSourceDriver
	list func(context.Context, string) (spi.RemoteAssetPage, error)
}

func (d migrationPageDriver) ListAssets(ctx context.Context, _ domain.MigrationSource, _, token string) (spi.RemoteAssetPage, error) {
	return d.list(ctx, token)
}

func TestMigrationInventoryTraversalBlockers(t *testing.T) {
	repeat := func(_ context.Context, _ string) (spi.RemoteAssetPage, error) {
		return spi.RemoteAssetPage{ContinuationToken: "next"}, nil
	}
	pages := 0
	unbounded := func(_ context.Context, _ string) (spi.RemoteAssetPage, error) {
		pages++
		return spi.RemoteAssetPage{ContinuationToken: strconv.Itoa(pages)}, nil
	}
	fail := func(cause error) func(context.Context, string) (spi.RemoteAssetPage, error) {
		return func(_ context.Context, token string) (spi.RemoteAssetPage, error) {
			if token == "" {
				return spi.RemoteAssetPage{ContinuationToken: "next"}, nil
			}
			return spi.RemoteAssetPage{}, domain.UpstreamError("read source page", cause)
		}
	}
	for _, tc := range []struct {
		name string
		list func(context.Context, string) (spi.RemoteAssetPage, error)
		want error
	}{
		{"repeated cursor", repeat, nil},
		{"page budget", unbounded, nil},
		{"next page 404", fail(domain.NotFound("next page")), nil},
		{"cancellation", fail(context.Canceled), context.Canceled},
		{"deadline", fail(context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := walkVerificationAssets(t.Context(), migrationPageDriver{list: tc.list}, domain.MigrationSource{}, "source", func(spi.RemoteAsset) error { return nil })
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			} else if blocker, ok := errors.AsType[MigrationParityBlocker](err); !ok || blocker.Code != parityInventoryIncomplete {
				t.Fatalf("inventory blocker = %v", err)
			}
		})
	}
}

type migrationCorruptBlobStore struct {
	spi.BlobStore
	body string
}

func (s migrationCorruptBlobStore) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(s.body)), nil
}
