package core

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"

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
