package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// Read the exact names the registry gets from each driver, including drivers
// whose Go package and format names differ (such as golang and go).
func discoverFormatNames(drivers fs.FS) (map[string]bool, error) {
	dirs, err := fs.ReadDir(drivers, ".")
	if err != nil {
		return nil, err
	}

	names := make(map[string]bool)
	fset := token.NewFileSet()
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		files, err := fs.ReadDir(drivers, dir.Name())
		if err != nil {
			return nil, err
		}
		var descriptors int
		for _, entry := range files {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			filename := path.Join(dir.Name(), entry.Name())
			src, err := fs.ReadFile(drivers, filename)
			if err != nil {
				return nil, err
			}
			file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv == nil || fn.Name.Name != "Descriptor" || fn.Body == nil {
					continue
				}
				for _, name := range descriptorNames(fn.Body) {
					if name == "" {
						return nil, fmt.Errorf("%s: FormatDescriptor.Name must be a non-empty string literal", filename)
					}
					names[name] = true
					descriptors++
				}
			}
		}
		if descriptors == 0 {
			return nil, fmt.Errorf("%s: no FormatDescriptor names found", dir.Name())
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no format drivers found")
	}
	return names, nil
}

func descriptorNames(body *ast.BlockStmt) []string {
	var names []string
	for node := range ast.Preorder(body) {
		lit, ok := node.(*ast.CompositeLit)
		if !ok {
			continue
		}
		typ, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || typ.Sel.Name != "FormatDescriptor" {
			continue
		}
		for _, elt := range lit.Elts {
			field, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := field.Key.(*ast.Ident)
			if ok && key.Name == "Name" {
				names = append(names, stringLiteral(field.Value))
			}
		}
	}
	return names
}

func stringLiteral(expr ast.Expr) string {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	value, _ := strconv.Unquote(lit.Value)
	return value
}

func isFormatAgnosticPackage(pkg string) bool {
	for _, layer := range []string{"internal/core", "internal/protocol", "internal/httpapi", "internal/store/postgres"} {
		if pkg == layer || strings.HasPrefix(pkg, layer+"/") {
			return true
		}
	}
	return false
}

type formatBranch struct {
	pos     token.Pos
	message string
}

func formatBranches(file *ast.File, names map[string]bool) []formatBranch {
	var violations []formatBranch
	for node := range ast.Preorder(file) {
		switch expr := node.(type) {
		case *ast.SwitchStmt:
			if field, ok := ast.Unparen(expr.Tag).(*ast.SelectorExpr); ok && field.Sel.Name == "Format" {
				violations = append(violations, formatBranch{field.Pos(), "switch on a Format field is forbidden"})
			}
		case *ast.CaseClause:
			for _, candidate := range expr.List {
				if name := stringLiteral(candidate); names[name] {
					violations = append(violations, formatBranch{candidate.Pos(), fmt.Sprintf("hardcoded format switch case %q", name)})
				}
			}
		case *ast.BinaryExpr:
			if expr.Op != token.EQL && expr.Op != token.NEQ {
				continue
			}
			for _, candidate := range []ast.Expr{expr.X, expr.Y} {
				if name := stringLiteral(candidate); names[name] {
					violations = append(violations, formatBranch{candidate.Pos(), fmt.Sprintf("hardcoded format comparison %s %q", expr.Op, name)})
				}
			}
		}
	}
	return violations
}

func TestFormatNameDiscovery(t *testing.T) {
	drivers := fstest.MapFS{
		"golang/descriptor.go": {Data: []byte(`package golang
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "go"}
}`)},
		"newdriver/driver.go": {Data: []byte(`package newdriver
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "new-format"}
}`)},
		"newdriver/driver_test.go": {Data: []byte(`package newdriver
func (*fake) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "test-only"}
}`)},
	}
	names, err := discoverFormatNames(drivers)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || !names["go"] || !names["new-format"] {
		t.Fatalf("unexpected format names: %v", names)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", `package example
func f(format string) bool { return format == "new-format" }`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if violations := formatBranches(file, names); len(violations) != 1 {
		t.Fatalf("newly discovered format must be rejected: %v", violations)
	}
}

func TestFormatBranchFixtures(t *testing.T) {
	names := map[string]bool{"go": true, "swift": true, "terraform": true, "pub": true}
	tests := []struct {
		name string
		body string
		want []string
	}{
		{"multi-value switch case", `switch value { case "swift", "terraform", "group": }`,
			[]string{`hardcoded format switch case "swift"`, `hardcoded format switch case "terraform"`}},
		{"equality in condition", `if value == "pub" { return }`, []string{`hardcoded format comparison == "pub"`}},
		{"reversed inequality with raw string", "if (`swift`) != value { return }", []string{`hardcoded format comparison != "swift"`}},
		{"escaped literal in tagless switch", `switch { case value == ("g\x6f"): }`, []string{`hardcoded format comparison == "go"`}},
		{"format field switch", `switch (repo.Format) { case driver.Descriptor().Name: }`, []string{"switch on a Format field is forbidden"}},
		{"registry dispatch", `registry.Get(repo.Format)`, nil},
		{"non-format comparison and switch", `if value != "proxy" { switch value { case "hosted", "group": } }`, nil},
		{"format value is data", `sink("swift"); fmt.Printf("terraform") // value == "pub"`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", "package example\nfunc f() { "+tt.body+"\n}", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			got := formatBranches(file, names)
			if len(got) != len(tt.want) {
				t.Fatalf("violations = %v, want %v", got, tt.want)
			}
			for i, want := range tt.want {
				if got[i].message != want {
					t.Errorf("violation = %q, want %q", got[i].message, want)
				}
			}
		})
	}
}

func TestFormatAgnosticPackageScope(t *testing.T) {
	for _, pkg := range []string{"internal/core", "internal/protocol", "internal/httpapi", "internal/store/postgres", "internal/protocol/subpackage"} {
		if !isFormatAgnosticPackage(pkg) {
			t.Errorf("%s must be checked for format branches", pkg)
		}
	}
	for _, pkg := range []string{"internal/formats/swift", "internal/migration/nexus3", "internal/corehelper", "cmd/arka"} {
		if isFormatAgnosticPackage(pkg) {
			t.Errorf("%s must be outside the format branch check", pkg)
		}
	}
}
