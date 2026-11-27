package e2e

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/google/uuid"
)

func (f operationsFixture) testS3AuthModes(t *testing.T) {
	// No bucket I/O is needed to change the persisted configuration. Prevent
	// the AWS SDK from consulting a developer's identities during this test.
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	awsDefault, static := "aws_default", "static"
	key, secret := "fixture-static-access", "fixture-static-secret"
	auto := false
	in := api.CreateStoragePoolRequest{Name: "auth-" + uuid.NewString(), Driver: "s3", Endpoint: "https://s3.example.invalid", Bucket: "fixture", AutoCreateBucket: &auto, AccessKey: key, SecretKey: secret}
	pool, err := f.auth.CreateStoragePool(f.ctx, in)
	mustOperations(t, err)
	id, err := domain.ParsePoolID(pool.ID)
	mustOperations(t, err)
	t.Cleanup(func() { mustOperations(t, f.auth.DeleteStoragePool(f.ctx, pool.ID)) })
	check := func(want string) {
		t.Helper()
		got, err := f.auth.GetStoragePool(f.ctx, pool.ID)
		mustOperations(t, err)
		hasStatic := want == "static"
		if got.Config.AuthMode != want || got.Config.HasAccessKey != hasStatic || got.Config.HasSecretKey != hasStatic {
			t.Fatal("incorrect auth mode or presence flags", got.Config)
		}
		view, err := json.Marshal(got.Config)
		mustOperations(t, err)
		if bytes.Contains(view, []byte(key)) || bytes.Contains(view, []byte(secret)) {
			t.Fatal("credential leaked in pool view")
		}
		var stored string
		mustOperations(t, f.db.Pool().QueryRow(f.ctx, "SELECT config #>> '{}' FROM storage_pools WHERE id=$1", id).Scan(&stored))
		if !strings.HasPrefix(stored, "enc:v1:") || strings.Contains(stored, secret) {
			t.Fatal("unprotected configuration in database")
		}
		actual, err := f.db.GetPool(f.ctx, id)
		mustOperations(t, err)
		var doc struct {
			AuthMode             string
			AccessKey, SecretKey *string
		}
		mustOperations(t, json.Unmarshal(actual.Config, &doc))
		if doc.AuthMode != want {
			t.Fatalf("persisted auth mode %q", doc.AuthMode)
		}
		if hasStatic {
			if doc.AccessKey == nil || *doc.AccessKey != key || doc.SecretKey == nil || *doc.SecretKey != secret {
				t.Fatal("wrong static credential pair")
			}
		} else if doc.AccessKey != nil || doc.SecretKey != nil {
			t.Fatal("static credentials survived switch to aws_default")
		}
	}
	check(static)
	// Old installations stored static pairs without an explicit authMode.
	legacy, err := f.db.GetPool(f.ctx, id)
	mustOperations(t, err)
	var legacyConfig map[string]json.RawMessage
	mustOperations(t, json.Unmarshal(legacy.Config, &legacyConfig))
	delete(legacyConfig, "authMode")
	legacy.Config, err = json.Marshal(legacyConfig)
	mustOperations(t, err)
	_, err = f.db.UpdatePool(f.ctx, legacy)
	mustOperations(t, err)
	old, err := f.auth.GetStoragePool(f.ctx, pool.ID)
	mustOperations(t, err)
	if old.Config.AuthMode != "static" || !old.Config.HasSecretKey {
		t.Fatal("legacy static pool lost its credential mode")
	}
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{Name: new("renamed-" + in.Name)})
	mustOperations(t, err)
	check(static)
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: &awsDefault, SecretKey: &secret})
	if !operationProblem(err, 400, "invalid_input") {
		t.Fatalf("expected rejection of conflicting credentials, got %v", err)
	}
	check(static)
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: &awsDefault})
	mustOperations(t, err)
	check(awsDefault)
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: &static})
	if !operationProblem(err, 400, "invalid_input") {
		t.Fatalf("missing static credentials: %v", err)
	}
	check(awsDefault)
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: &static, AccessKey: &key, SecretKey: &secret})
	mustOperations(t, err)
	check(static)
	in.Name = "role-" + uuid.NewString()
	in.AuthMode = awsDefault
	in.AccessKey = ""
	in.SecretKey = ""
	role, err := f.auth.CreateStoragePool(f.ctx, in)
	mustOperations(t, err)
	if role.Config.AuthMode != awsDefault || role.Config.HasSecretKey || role.Config.HasAccessKey {
		t.Fatal("wrong new role pool summary")
	}
	mustOperations(t, f.auth.DeleteStoragePool(f.ctx, role.ID))
}
