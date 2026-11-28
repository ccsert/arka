package postgres

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLicenseMigrationBackfillsExistingEvidence(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ARKA_TEST_USAGE_DATABASE_URL to an isolated PostgreSQL database")
	}
	ctx := t.Context()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := pgx.Identifier{"license_upgrade_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `CREATE TABLE schema_migrations (version text PRIMARY KEY, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range names {
		name := strings.TrimPrefix(path, "migrations/")
		if name == "0021_license_policy_gate.sql" {
			break
		}
		raw, err := migrationFiles.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply initial migration %s: %v", name, err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO schema_migrations (version,checksum) VALUES ($1,$2)", name, fmt.Sprintf("%x", sha256.Sum256(raw))); err != nil {
			t.Fatal(err)
		}
	}

	digest, profile := strings.Repeat("b", 64), wire.InputProfile("archive.tgz")
	if _, err := pool.Exec(ctx, `INSERT INTO scanner_artifact_evidence
	 (sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx)
	 VALUES ($1,$2,'grype','old-engine','old-db',now(),'[]','{"components":[]}',
	  '{"packages":[{"name":"legacy-package","licenseDeclared":"mit"}]}')`, digest, profile); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	store := Store{pool: pool}
	got, err := store.ReadLicenseEvidence(ctx, []domain.Asset{{RepoID: domain.NewRepoID(), Path: "archive.tgz", SHA256: digest}}, true)
	if err != nil || len(got) != 1 || got[0] == nil || len(got[0].Components) != 1 ||
		got[0].Components[0].ComponentName != "legacy-package" || got[0].Components[0].NormalizedExpression != "MIT" {
		t.Fatalf("backfilled evidence = %+v, %v", got, err)
	}
}
