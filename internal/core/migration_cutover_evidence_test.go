package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type cutoverEvidenceDriver struct{ *stubMigrationDriver }

func (cutoverEvidenceDriver) PlanCutover(context.Context, domain.MigrationSource, string, domain.Repository) (spi.MigrationCutoverPlan, error) {
	return spi.MigrationCutoverPlan{RepositoryValid: true}, nil
}

type cutoverEvidenceStore struct {
	spi.MigrationCutoverStore
	items    map[string]spi.MigrationItem
	evidence *string
}

func (s *cutoverEvidenceStore) RecordMigrationItems(_ context.Context, _ spi.MigrationCutoverState, items []spi.MigrationItem, retry bool) error {
	for _, item := range items {
		if retry && s.items[item.Key].Status != spi.MigrationFailed {
			continue
		}
		s.items[item.Key] = item
	}
	return nil
}
func (s *cutoverEvidenceStore) MigrationCutoverReport(context.Context, domain.MigrationJobID, spi.MigrationItemFilter) (spi.MigrationCutoverState, error) {
	var result spi.MigrationCutoverState
	for _, item := range s.items {
		if item.Status == spi.MigrationFailed {
			result.Counts = append(result.Counts, spi.MigrationItemCount{Kind: item.Kind, Status: item.Status, Count: 1})
		}
	}
	return result, nil
}
func (s *cutoverEvidenceStore) FailedMigrationKeys(context.Context, domain.MigrationJobID, spi.MigrationItemFilter) ([]string, error) {
	var keys []string
	for _, item := range s.items {
		if item.Status == spi.MigrationFailed {
			keys = append(keys, item.Key)
		}
	}
	return keys, nil
}
func (*cutoverEvidenceStore) MarkMissingMigrationAssets(context.Context, spi.MigrationCutoverState) error {
	return nil
}
func (*cutoverEvidenceStore) ApplyMigrationGovernance(context.Context, spi.MigrationCutoverState, spi.MigrationCutoverPlan) error {
	return nil
}
func (*cutoverEvidenceStore) MigrationTargetEvidence(context.Context, domain.RepoID, bool) (string, error) {
	return "evidence", nil
}
func (*cutoverEvidenceStore) ApplyMigrationWritePolicy(_ context.Context, _ spi.MigrationCutoverState, _ domain.WritePolicy, evidence string) (string, error) {
	return evidence, nil
}
func (s *cutoverEvidenceStore) FinishMigrationCutover(_ context.Context, _ spi.MigrationCutoverState, _ bool, evidence *string) error {
	s.evidence = evidence
	return nil
}

func TestCutoverPersistedBlockersMatchParity(t *testing.T) {
	const path = "artifact.bin"
	for _, tc := range []struct {
		name, item, body string
		remote           spi.RemoteAssetPage
		code             MigrationParityCode
	}{
		{"incomplete inventory", "inventory", "", spi.RemoteAssetPage{InventoryMissing: true}, parityInventoryIncomplete},
		{"digestless large asset", path, "", spi.RemoteAssetPage{Items: []spi.RemoteAsset{{Path: path, SizeBytes: maxShadowReadBytes + 1}}}, parityDigestMissing},
		{"short source stream", path, "abc", spi.RemoteAssetPage{Items: []spi.RemoteAsset{{Path: path, SizeBytes: 4}}}, parityByteReadFailed},
		{"final parity against extra target asset", "inventory", "", spi.RemoteAssetPage{}, parityExtraAsset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			driver := &stubMigrationDriver{
				repos:        []spi.RemoteRepository{{Name: "legacy", Format: "raw", Type: "hosted"}},
				pagesByToken: map[string]spi.RemoteAssetPage{"": tc.remote},
				payloads:     map[string][]byte{path: []byte(tc.body)},
			}
			k, db, admin, source := newWorkflowTestEnv(t, nil)
			k.migrationDrivers.MustRegister(cutoverEvidenceDriver{driver})
			target, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{Name: "target", Format: "raw", Type: domain.RepoTypeHosted})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: target, RelPath: path, Body: bytes.NewBufferString("good")}); err != nil {
				t.Fatal(err)
			}
			job, err := db.CreateMigrationJob(ctx, domain.MigrationJob{
				ID: domain.NewMigrationJobID(), SourceRepoName: "legacy", SourceID: source.ID, TargetRepoID: target.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			store := &cutoverEvidenceStore{items: make(map[string]spi.MigrationItem)}
			if err := k.runCutover(ctx, admin, source, target, job, store, spi.MigrationCutoverState{Mode: "sync"}); err != nil {
				t.Fatal(err)
			}
			item := store.items[tc.item]
			if store.evidence != nil || (tc.item == path && item.Status != spi.MigrationFailed) ||
				(tc.item == "inventory" && item.Status != spi.MigrationBlocked) {
				t.Fatalf("unexpected blocked store state: %+v", store)
			}
			var persisted struct{ Blockers []MigrationParityBlocker }
			if err := json.Unmarshal([]byte(item.Reason), &persisted); err != nil {
				t.Fatal(err)
			}
			result, err := k.VerifyMigrationParity(ctx, admin, source.ID, VerifyMigrationInput{
				SourceRepoName: job.SourceRepoName, TargetRepoID: target.ID, AllowExtraInArka: new(false),
			})
			if err != nil || result.ReadyForCutover || len(persisted.Blockers) != 1 ||
				persisted.Blockers[0].Code != tc.code || !slices.Equal(result.Blockers, persisted.Blockers) {
				t.Fatalf("verify=%+v persisted=%+v err=%v", result, persisted, err)
			}
			if item.Status == spi.MigrationFailed {
				driver.pagesByToken[""] = spi.RemoteAssetPage{Items: []spi.RemoteAsset{{Path: path, SizeBytes: 4}}}
				driver.payloads[path] = []byte("good")
				if err := k.runCutover(ctx, admin, source, target, job, store, spi.MigrationCutoverState{Mode: "retry", GovernanceEvidence: new("evidence")}); err != nil {
					t.Fatal(err)
				}
				if store.evidence == nil || store.items[path].Status != spi.MigrationSucceeded || store.items[path].Reason != "" ||
					store.items["inventory"].Status != spi.MigrationSucceeded {
					t.Fatalf("successful retry should clear blockers: %+v", store)
				}
			}
		})
	}
}

type migrationOversizedBlobStore struct {
	spi.BlobStore
	oldDigest string
	oldOpens  int
	newOpens  int
}

func (s *migrationOversizedBlobStore) Open(ctx context.Context, sha256 string) (io.ReadCloser, error) {
	if sha256 == s.oldDigest {
		s.oldOpens++
		return io.NopCloser(io.LimitReader(migrationZeroReader{}, 65<<20)), nil
	}
	s.newOpens++
	return s.BlobStore.Open(ctx, sha256)
}

func TestCutoverReplacesLargeTargetWithSmallDigestlessAsset(t *testing.T) {
	const path = "artifact.bin"
	newBody := bytes.Repeat([]byte("a"), 1024)
	for _, mode := range []string{"sync", "retry"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			driver := &stubMigrationDriver{
				repos: []spi.RemoteRepository{{Name: "legacy", Format: "raw", Type: "hosted"}},
				pagesByToken: map[string]spi.RemoteAssetPage{"": {Items: []spi.RemoteAsset{{
					Path: path, SizeBytes: int64(len(newBody)), SizeKnown: true,
				}}}},
				payloads: make(map[string][]byte),
			}
			k, db, admin, source := newWorkflowTestEnv(t, nil)
			k.migrationDrivers.MustRegister(cutoverEvidenceDriver{driver})
			target, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{Name: "target", Format: "raw", Type: domain.RepoTypeHosted})
			if err != nil {
				t.Fatal(err)
			}
			oldDigest := strings.Repeat("a", 64)
			if _, err := db.UpsertAsset(ctx, domain.Asset{RepoID: target.ID, Path: path, SizeBytes: 65 << 20, SHA256: oldDigest}); err != nil {
				t.Fatal(err)
			}
			blobs, err := k.blobStoreForPool(ctx, target.PoolID)
			if err != nil {
				t.Fatal(err)
			}
			wrapped := &migrationOversizedBlobStore{BlobStore: blobs, oldDigest: oldDigest}
			k.poolCache[target.PoolID] = k.cacheBlobStore(wrapped, time.Time{})
			job, err := db.CreateMigrationJob(ctx, domain.MigrationJob{
				ID: domain.NewMigrationJobID(), SourceRepoName: "legacy", SourceID: source.ID, TargetRepoID: target.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			store := &cutoverEvidenceStore{items: make(map[string]spi.MigrationItem)}
			if mode == "retry" {
				if err := k.runCutover(ctx, admin, source, target, job, store, spi.MigrationCutoverState{Mode: "sync"}); err != nil {
					t.Fatal(err)
				}
				if store.items[path].Status != spi.MigrationFailed {
					t.Fatalf("expected an asset failure before retry: %+v", store.items)
				}
			}
			driver.payloads[path] = newBody
			if err := k.runCutover(ctx, admin, source, target, job, store, spi.MigrationCutoverState{Mode: mode, GovernanceEvidence: new("evidence")}); err != nil {
				t.Fatal(err)
			}
			if wrapped.oldOpens != 0 || wrapped.newOpens < 2 || store.evidence == nil ||
				store.items[path].Status != spi.MigrationSucceeded || store.items["inventory"].Status != spi.MigrationSucceeded {
				t.Fatalf("old opens=%d new opens=%d items=%+v verified=%t", wrapped.oldOpens, wrapped.newOpens, store.items, store.evidence != nil)
			}
			replacement, err := db.GetAssetByPath(ctx, target.ID, path)
			if err != nil || replacement.SizeBytes != int64(len(newBody)) || replacement.SHA256 != sha256Hex(newBody) {
				t.Fatalf("replacement=%+v err=%v", replacement, err)
			}
		})
	}
}

func TestCutoverLengthMismatchLeavesExistingAssetIntact(t *testing.T) {
	const path = "artifact.bin"
	const original = "original contents"
	const response = "replacement"
	for _, tc := range []struct {
		name     string
		declared int64
	}{
		{"explicit zero", 0},
		{"longer than declared", int64(len(response) - 1)},
		{"shorter than declared", int64(len(response) + 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			driver := &stubMigrationDriver{
				repos: []spi.RemoteRepository{{Name: "legacy", Format: "raw", Type: "hosted"}},
				pagesByToken: map[string]spi.RemoteAssetPage{"": {Items: []spi.RemoteAsset{{
					Path: path, SizeKnown: true, SizeBytes: tc.declared, SHA256: sha256Hex([]byte(response)),
				}}}},
				payloads: map[string][]byte{path: []byte(response)},
			}
			k, db, admin, source := newWorkflowTestEnv(t, nil)
			k.migrationDrivers.MustRegister(cutoverEvidenceDriver{driver})
			target, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{Name: "target", Format: "raw", Type: domain.RepoTypeHosted})
			if err != nil {
				t.Fatal(err)
			}
			previous, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: target, RelPath: path, Body: strings.NewReader(original)})
			if err != nil {
				t.Fatal(err)
			}
			job, err := db.CreateMigrationJob(ctx, domain.MigrationJob{
				ID: domain.NewMigrationJobID(), SourceRepoName: "legacy", SourceID: source.ID, TargetRepoID: target.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			store := &cutoverEvidenceStore{items: make(map[string]spi.MigrationItem)}
			if err := k.runCutover(ctx, admin, source, target, job, store, spi.MigrationCutoverState{Mode: "sync"}); err != nil {
				t.Fatal(err)
			}
			item := store.items[path]
			var reason struct{ Blockers []MigrationParityBlocker }
			if err := json.Unmarshal([]byte(item.Reason), &reason); err != nil || len(reason.Blockers) != 1 ||
				reason.Blockers[0].Code != parityByteReadFailed || !strings.Contains(reason.Blockers[0].Detail, "sha256 evidence rejected") ||
				item.Status != spi.MigrationFailed || store.evidence != nil {
				t.Fatalf("expected a length blocker: %+v, %v", item, err)
			}

			current, body, err := k.GetAsset(ctx, target, path)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			data, err := io.ReadAll(body)
			if err != nil || string(data) != original || current.ID != previous.ID || current.SHA256 != previous.SHA256 {
				t.Fatalf("original asset changed: body=%q current=%+v err=%v", data, current, err)
			}
		})
	}
}
