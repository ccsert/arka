package core

import (
	"bytes"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestMigrationParityEvidence(t *testing.T) {
	const path = "archive.bin"
	const good = "good"
	const sameSize = "evil"
	for _, test := range []struct {
		name        string
		remote      spi.RemoteAsset
		body        string
		missingPage bool
		dropTarget  bool
		code        MigrationParityCode
		byteMatches int64
	}{
		{name: "same size different bytes", body: sameSize, code: parityDigestMismatch},
		{name: "matching bytes without checksum", body: good, byteMatches: 1},
		{name: "matching bytes with malformed checksum", remote: spi.RemoteAsset{SHA256: "invalid"}, body: good, byteMatches: 1},
		{name: "supported legacy checksum", remote: spi.RemoteAsset{SHA256: "invalid", SHA1: "fc19318dd13128ce14344d066510a982269c241b"}},
		{name: "unreadable source bytes", code: parityByteReadFailed},
		{name: "unreadable target bytes", body: good, dropTarget: true, code: parityByteReadFailed},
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
