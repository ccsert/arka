package archtest

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "github.com/ccsert/arka/"

var knownFormatLiterals = map[string]bool{
	`"raw"`:      true,
	`"maven"`:    true,
	`"npm"`:      true,
	`"pypi"`:     true,
	`"oci"`:      true,
	`"go"`:       true,
	`"cargo"`:    true,
	`"helm"`:     true,
	`"conan"`:    true,
	`"nuget"`:       true,
	`"apt"`:         true,
	`"rpm"`:         true,
	`"composer"`:    true,
	`"rubygems"`:    true,
	`"huggingface"`: true,
}

// TestArchitecturalBoundaries enforces Arka's micro-kernel, type discipline, and extensibility invariants.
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
		if d.IsDir() {
			// Rule 7b: Never re-introduce a parallel MemoryStore under internal/store/.
			relDir, _ := filepath.Rel(repoRoot, p)
			if strings.HasPrefix(filepath.ToSlash(relDir), "internal/store/") && strings.Contains(strings.ToLower(d.Name()), "memory") {
				t.Errorf("ARCH VIOLATION: parallel MemoryStore directory %s is forbidden; use real PostgreSQL", relDir)
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}

		rel, _ := filepath.Rel(repoRoot, p)
		relSlash := filepath.ToSlash(rel)
		pkgRel := filepath.ToSlash(filepath.Dir(rel))

		// Rule 8: File size ceiling preventing god-file regression.
		lines := countLines(t, p)
		maxLines := 700
		if strings.HasPrefix(pkgRel, "internal/formats/") {
			maxLines = 1600
		}
		if lines > maxLines {
			t.Errorf("SIZE GUARD VIOLATION in %s: %d lines exceeds ceiling of %d; split into cohesive files", relSlash, lines, maxLines)
		}

		file, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Errorf("parse %s: %v", relSlash, err)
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
						t.Errorf("ARCH VIOLATION in %s: core must not import %s", relSlash, target)
					}
				}
			}

			// Rule 2: Format plugins MUST NOT import other formats, HTTP management layer, or postgres store.
			if strings.HasPrefix(pkgRel, "internal/formats/") {
				selfFormat := pkgRel
				if strings.HasPrefix(target, modulePrefix+"internal/formats/") && !strings.HasPrefix(target, modulePrefix+selfFormat) {
					t.Errorf("ARCH VIOLATION in %s: cross-format import %s", relSlash, target)
				}
				for _, forbidden := range []string{
					modulePrefix + "internal/httpapi",
					modulePrefix + "internal/store/postgres",
					"github.com/jackc/pgx",
					"database/sql",
				} {
					if strings.HasPrefix(target, forbidden) {
						t.Errorf("ARCH VIOLATION in %s: format driver must not import %s", relSlash, target)
					}
				}
			}

			// Rule 3: HTTP API & protocol router MUST NOT touch SQL/pgx directly.
			if pkgRel == "internal/httpapi" || pkgRel == "internal/protocol" {
				if strings.HasPrefix(target, "github.com/jackc/pgx") || target == "database/sql" {
					t.Errorf("ARCH VIOLATION in %s: HTTP layer must not import %s", relSlash, target)
				}
			}
		}

		// Rule 4: Zero untyped map[string]any in HTTP API or Core layers.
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
					t.Errorf("TYPE DISCIPLINE VIOLATION in %s:%d: map[string]any is forbidden in %s; use a typed struct", relSlash, pos.Line, pkgRel)
				}
				return true
			})
		}

		// Rule 5: Zero hardcoded format-name switches inside core, protocol, httpapi, or postgres store.
		if pkgRel == "internal/core" || pkgRel == "internal/protocol" || pkgRel == "internal/httpapi" || pkgRel == "internal/store/postgres" {
			ast.Inspect(file, func(n ast.Node) bool {
				cc, ok := n.(*ast.CaseClause)
				if !ok {
					return true
				}
				for _, expr := range cc.List {
					lit, ok := expr.(*ast.BasicLit)
					if ok && lit.Kind == token.STRING && knownFormatLiterals[lit.Value] {
						pos := fset.Position(lit.Pos())
						t.Errorf("EXTENSIBILITY VIOLATION in %s:%d: hardcoded format switch case %s is forbidden in %s; dispatch via spi.FormatRegistry", relSlash, pos.Line, lit.Value, pkgRel)
					}
				}
				return true
			})
		}

		// Rule 7a: Domain entity structs MUST NOT carry HTTP json: tags (use pkg/api DTOs).
		if pkgRel == "internal/domain" {
			ast.Inspect(file, func(n ast.Node) bool {
				field, ok := n.(*ast.Field)
				if !ok || field.Tag == nil {
					return true
				}
				if strings.Contains(field.Tag.Value, `json:"`) {
					pos := fset.Position(field.Tag.Pos())
					t.Errorf("BOUNDARY VIOLATION in %s:%d: domain structs must not declare json: tags; map to pkg/api DTOs instead", relSlash, pos.Line)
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

// TestMigrationHygiene enforces strictly sequential migration numbering and bans format CHECK constraints.
func TestMigrationHygiene(t *testing.T) {
	migDir, err := filepath.Abs("../store/postgres/migrations")
	if err != nil {
		t.Fatalf("resolve migrations dir: %v", err)
	}
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}

	prefixRe := regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)
	formatCheckRe := regexp.MustCompile(`(?i)\bformat\b\s+IN\s*\(`)

	var nums []int
	seen := make(map[int]string)

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := prefixRe.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("MIGRATION NAMING VIOLATION: %s must match ^\\d{4}_[a-z0-9_]+\\.sql$", e.Name())
			continue
		}
		num, _ := strconv.Atoi(m[1])
		if prev, dup := seen[num]; dup {
			t.Errorf("MIGRATION SEQUENCE VIOLATION: duplicate migration number %04d (%s and %s)", num, prev, e.Name())
		}
		seen[num] = e.Name()
		nums = append(nums, num)

		raw, err := os.ReadFile(filepath.Join(migDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		if formatCheckRe.Match(raw) {
			t.Errorf("SCHEMA EXTENSIBILITY VIOLATION in %s: hardcoded SQL CHECK (format IN (...)) is forbidden; formats are validated dynamically by spi.FormatRegistry", e.Name())
		}
	}

	sort.Ints(nums)
	for i, n := range nums {
		expected := i + 1
		if n != expected {
			t.Errorf("MIGRATION SEQUENCE GAP: expected %04d, got %04d", expected, n)
		}
	}
}

// TestConsoleDesignAndTypeGuardrails prevents UI regressions (AI gradients, native form controls, explicit any).
func TestConsoleDesignAndTypeGuardrails(t *testing.T) {
	consoleSrc, err := filepath.Abs("../../console/src")
	if err != nil {
		t.Fatalf("resolve console/src: %v", err)
	}
	if _, err := os.Stat(consoleSrc); os.IsNotExist(err) {
		t.Skip("console/src not present")
	}

	explicitAnyRe := regexp.MustCompile(`(:\s*any\b|\bas\s+any\b)`)
	nativeControlRe := regexp.MustCompile(`(<select\b|type="number"|type="checkbox"|type="file")`)
	slopRe := regexp.MustCompile(`(bg-gradient|hover:-translate-y|!important)`)

	err = filepath.WalkDir(consoleSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, _ := filepath.Rel(consoleSrc, p)
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if relSlash == "client" {
				return filepath.SkipDir // generated OpenAPI client
			}
			return nil
		}
		if !strings.HasSuffix(p, ".ts") && !strings.HasSuffix(p, ".tsx") && !strings.HasSuffix(p, ".css") {
			return nil
		}

		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		text := string(raw)

		if slopRe.MatchString(text) {
			t.Errorf("UI CRAFT VIOLATION in console/src/%s: decorative gradients, hover bounce, or !important are forbidden under Linear minimalism", relSlash)
		}
		if (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx")) && explicitAnyRe.MatchString(text) {
			t.Errorf("TS TYPE VIOLATION in console/src/%s: explicit `any` is forbidden", relSlash)
		}
		if strings.HasPrefix(relSlash, "pages/") && nativeControlRe.MatchString(text) {
			t.Errorf("UI CONTROL VIOLATION in console/src/%s: native <select>/number/checkbox/file controls are forbidden in pages; use components/ui/*", relSlash)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk console/src: %v", err)
	}
}

func countLines(t *testing.T, p string) int {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		n++
	}
	return n
}
