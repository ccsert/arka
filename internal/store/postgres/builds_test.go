package postgres

import (
	"testing"
)

func TestLiveBuildMigrationReplay(t *testing.T) {
	s := openIdentityTestStore(t)
	raw, err := migrationFiles.ReadFile("migrations/0033_properties_and_builds.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Pool().Exec(t.Context(), string(raw)); err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := s.Pool().QueryRow(t.Context(), "SELECT count(*) FROM schema_migrations WHERE version='0033_properties_and_builds.sql'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("migration records = %d, %v", count, err)
	}
}
