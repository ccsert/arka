package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const modulePrefix = "github.com/ccsert/arka/"

// TestArchitecturalBoundaries enforces Arka's clean-room micro-kernel invariants on every `go test` run.
func TestArchitecturalBoundaries(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	internalDir := filepath.Join(repoRoot, "internal")
	fset := token.NewFileSet()

	err = filepath.WalkDir(internalDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}

		rel, _ := filepath.Rel(repoRoot, p)
		pkgRel := filepath.ToSlash(filepath.Dir(rel))

		file, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Errorf("parse %s: %v", rel, err)
			return nil
		}

		for _, imp := range file.Imports {
			target := strings.Trim(imp.Path.Value, `"`)

			// Rule 1: internal/core MUST remain 100% format-, storage-, migration-, and HTTP-agnostic.
			if pkgRel == "internal/core" {
				for _, forbidden := range []string{
					modulePrefix + "internal/formats/",
					modulePrefix + "internal/storage/",
					modulePrefix + "internal/migration/",
					modulePrefix + "internal/httpapi",
					modulePrefix + "internal/store/postgres",
					"github.com/jackc/pgx",
					"database/sql",
				} {
					if strings.HasPrefix(target, forbidden) {
						t.Errorf("ARCH VIOLATION in %s: core must not import %s", rel, target)
					}
				}
			}

			// Rule 2: Format plugins MUST NOT import other formats, HTTP management layer, or postgres store.
			if strings.HasPrefix(pkgRel, "internal/formats/") {
				selfFormat := pkgRel
				if strings.HasPrefix(target, modulePrefix+"internal/formats/") && !strings.HasPrefix(target, modulePrefix+selfFormat) {
					t.Errorf("ARCH VIOLATION in %s: cross-format import %s", rel, target)
				}
				for _, forbidden := range []string{
					modulePrefix + "internal/httpapi",
					modulePrefix + "internal/store/postgres",
					"github.com/jackc/pgx",
					"database/sql",
				} {
					if strings.HasPrefix(target, forbidden) {
						t.Errorf("ARCH VIOLATION in %s: format driver must not import %s", rel, target)
					}
				}
			}

			// Rule 3: HTTP API & protocol router MUST NOT touch SQL/pgx directly.
			if pkgRel == "internal/httpapi" || pkgRel == "internal/protocol" {
				if strings.HasPrefix(target, "github.com/jackc/pgx") || target == "database/sql" {
					t.Errorf("ARCH VIOLATION in %s: HTTP layer must not import %s", rel, target)
				}
			}
		}

		// Rule 4: Zero untyped `map[string]any` in HTTP API or Core layers (strong DTOs only).
		if pkgRel == "internal/httpapi" || pkgRel == "internal/core" {
			ast.Inspect(file, func(n ast.Node) bool {
				mt, ok := n.(*ast.MapType)
				if !ok {
					return true
				}
				k, kok := mt.Key.(*ast.Ident)
				v, vok := mt.Value.(*ast.Ident)
				if kok && vok && k.Name == "string" && (v.Name == "any" || v.Name == "interface{}") {
					pos := fset.Position(mt.Pos())
					t.Errorf("TYPE DISCIPLINE VIOLATION in %s:%d: map[string]any is forbidden in %s; use a typed struct", rel, pos.Line, pkgRel)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}
