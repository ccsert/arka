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

// The parser resolves lexical identifiers within each file. Package-level
// constants are also indexed by name so references from sibling files resolve.
func formatConstantExpressions(files []*ast.File) (map[*ast.Object]ast.Expr, map[string]*ast.Object) {
	values := make(map[*ast.Object]ast.Expr)
	packageNames := make(map[string]*ast.Object)
	for _, file := range files {
		for node := range ast.Preorder(file) {
			decl, ok := node.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				continue
			}
			var expressions []ast.Expr
			for _, spec := range decl.Specs {
				value := spec.(*ast.ValueSpec)
				if len(value.Values) > 0 {
					expressions = value.Values
				}
				for i, name := range value.Names {
					if name.Obj != nil && i < len(expressions) {
						values[name.Obj] = expressions[i]
						if file.Scope.Lookup(name.Name) == name.Obj {
							packageNames[name.Name] = name.Obj
						}
					}
				}
			}
		}
	}
	return values, packageNames
}

func formatConstantString(expr ast.Expr, values map[*ast.Object]ast.Expr, packageNames map[string]*ast.Object, seen map[*ast.Object]bool) (string, bool) {
	switch node := ast.Unparen(expr).(type) {
	case *ast.Ident:
		obj := node.Obj
		if obj == nil {
			obj = packageNames[node.Name]
		}
		value, ok := values[obj]
		if !ok || seen[obj] {
			return "", false
		}
		seen[obj] = true
		defer delete(seen, obj)
		return formatConstantString(value, values, packageNames, seen)
	case *ast.CallExpr:
		if name, ok := ast.Unparen(node.Fun).(*ast.Ident); ok && name.Name == "string" &&
			name.Obj == nil && packageNames[name.Name] == nil && len(node.Args) == 1 && !node.Ellipsis.IsValid() {
			return formatConstantString(node.Args[0], values, packageNames, seen)
		}
	case *ast.BinaryExpr:
		if node.Op == token.ADD {
			left, leftOK := formatConstantString(node.X, values, packageNames, seen)
			right, rightOK := formatConstantString(node.Y, values, packageNames, seen)
			return left + right, leftOK && rightOK
		}
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			value, err := strconv.Unquote(node.Value)
			return value, err == nil
		}
	}
	return "", false
}

type formatAssignment struct {
	assignment *ast.AssignStmt
	scope      ast.Node
	function   ast.Node
	value      ast.Expr
}

// Index writes by symbol. A branch contributes possible values throughout
// its function, while a straight-line write replaces earlier values.
func formatAssignments(file *ast.File) map[*ast.Object][]formatAssignment {
	writes := make(map[*ast.Object][]formatAssignment)
	ast.PreorderStack(file, nil, func(node ast.Node, stack []ast.Node) bool {
		assign, ok := node.(*ast.AssignStmt)
		if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != len(assign.Rhs) {
			return true
		}
		scope := stack[len(stack)-1]
		for i := len(stack) - 2; i >= 0; i-- {
			if _, ok := scope.(*ast.BlockStmt); !ok {
				break
			}
			block, ok := stack[i].(*ast.BlockStmt)
			if !ok {
				break
			}
			scope = block
		}
		var function ast.Node = file
		for i := len(stack) - 1; i >= 0; i-- {
			switch stack[i].(type) {
			case *ast.FuncDecl, *ast.FuncLit:
				function = stack[i]
			}
			if function != file {
				break
			}
		}
		for i, lhs := range assign.Lhs {
			if ident, ok := ast.Unparen(lhs).(*ast.Ident); ok && ident.Obj != nil {
				writes[ident.Obj] = append(writes[ident.Obj], formatAssignment{assign, scope, function, assign.Rhs[i]})
			}
		}
		return true
	})
	return writes
}

// A dedicated format input may be a parameter. Other names only qualify when
// their initializer comes from a Format field or another known format value.
func formatSource(expr ast.Expr, writes map[*ast.Object][]formatAssignment, seen map[*ast.Ident]bool) (format, field bool) {
	switch node := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		return node.Sel.Name == "Format", node.Sel.Name == "Format"
	case *ast.Ident:
		obj := node.Obj
		if obj != nil && !seen[node] {
			seen[node] = true
			defer delete(seen, node)
			assignments := writes[obj]
			for i := len(assignments) - 1; i >= 0; i-- {
				write := assignments[i]
				if write.assignment.End() > node.Pos() || node.Pos() < write.function.Pos() || node.Pos() >= write.function.End() {
					continue
				}
				matches, fromField := formatSource(write.value, writes, seen)
				format, field = format || matches, field || fromField
				switch write.scope.(type) {
				case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.SwitchStmt, *ast.IfStmt:
					if write.scope.Pos() <= node.Pos() && node.Pos() < write.scope.End() {
						return format, field
					}
				}
			}
			var initial ast.Expr
			switch decl := obj.Decl.(type) {
			case *ast.AssignStmt:
				if len(decl.Lhs) == len(decl.Rhs) {
					for i, lhs := range decl.Lhs {
						if ident, ok := lhs.(*ast.Ident); ok && ident.Obj == obj {
							initial = decl.Rhs[i]
							break
						}
					}
				}
			case *ast.ValueSpec:
				for i, name := range decl.Names {
					if name.Obj == obj && i < len(decl.Values) {
						initial = decl.Values[i]
						break
					}
				}
			}
			if initial != nil {
				matches, fromField := formatSource(initial, writes, seen)
				return format || matches, field || fromField
			}
		}
		switch node.Name {
		case "format", "formatName", "repoFormat", "repositoryFormat":
			return true, field
		}
	}
	return format, field
}

func formatBranches(files []*ast.File, names map[string]bool) []formatBranch {
	values, packageNames := formatConstantExpressions(files)
	formatName := func(expr ast.Expr) string {
		value, ok := formatConstantString(expr, values, packageNames, make(map[*ast.Object]bool))
		if !ok {
			return ""
		}
		return value
	}
	var violations []formatBranch
	for _, file := range files {
		writes := formatAssignments(file)
		for node := range ast.Preorder(file) {
			switch expr := node.(type) {
			case *ast.SwitchStmt:
				format, field := formatSource(expr.Tag, writes, make(map[*ast.Ident]bool))
				if field {
					violations = append(violations, formatBranch{expr.Tag.Pos(), "switch on a Format field is forbidden"})
				}
				if !format {
					continue
				}
				for _, stmt := range expr.Body.List {
					for _, candidate := range stmt.(*ast.CaseClause).List {
						if name := formatName(candidate); names[name] {
							violations = append(violations, formatBranch{candidate.Pos(), fmt.Sprintf("hardcoded format switch case %q", name)})
						}
					}
				}
			case *ast.BinaryExpr:
				if expr.Op != token.EQL && expr.Op != token.NEQ {
					continue
				}
				for _, operands := range [][2]ast.Expr{{expr.X, expr.Y}, {expr.Y, expr.X}} {
					if format, _ := formatSource(operands[0], writes, make(map[*ast.Ident]bool)); !format {
						continue
					}
					if name := formatName(operands[1]); names[name] {
						violations = append(violations, formatBranch{operands[1].Pos(), fmt.Sprintf("hardcoded format comparison %s %q", expr.Op, name)})
					}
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
func f(format string) bool { return format == "new-format" }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if violations := formatBranches([]*ast.File{file}, names); len(violations) != 1 {
		t.Fatalf("newly discovered format must be rejected: %v", violations)
	}
}

func TestFormatBranchFixtures(t *testing.T) {
	names := map[string]bool{"go": true, "swift": true, "terraform": true, "pub": true, "helm": true}
	tests := []struct {
		name string
		body string
		want []string
	}{
		{"multi-value switch case", `switch format { case "swift", "terraform", "group": }`,
			[]string{`hardcoded format switch case "swift"`, `hardcoded format switch case "terraform"`}},
		{"equality in condition", `if repo.Format == "pub" { return }`, []string{`hardcoded format comparison == "pub"`}},
		{"reversed inequality with raw string", "if (`swift`) != repo.Format { return }", []string{`hardcoded format comparison != "swift"`}},
		{"escaped literal in tagless switch", `switch { case repo.Format == ("g\x6f"): }`, []string{`hardcoded format comparison == "go"`}},
		{"format field switch", `switch (repo.Format) { case driver.Descriptor().Name: }`, []string{"switch on a Format field is forbidden"}},
		{"format field initialized in switch", `switch f := repo.Format; f { case driver.Descriptor().Name: }`, []string{"switch on a Format field is forbidden"}},
		{"local constants and format alias", `const helmFormat = "he" + "lm"; f := repo.Format; alias := f; if helmFormat != alias { return }`, []string{`hardcoded format comparison != "helm"`}},
		{"constant case", `const swiftFormat = "swift"; switch format { case swiftFormat: }`, []string{`hardcoded format switch case "swift"`}},
		{"unrelated values with format spelling", `const goAction = "go"; if action == goAction { switch action { case "go": } }`, nil},
		{"shadowed format alias", `f := repo.Format; { f := action; if f == "go" { return } }`, nil},
		{"standalone assignment and converted constant", `var f string; f = repo.Format; if f == string("go") { return }`, []string{`hardcoded format comparison == "go"`}},
		{"standalone assignment followed by switch", `var f string; f = repo.Format; switch f { case string("go"): }`, []string{"switch on a Format field is forbidden", `hardcoded format switch case "go"`}},
		{"nested block assigns format", `var f string; { f = repo.Format }; if f == "go" { return }`, []string{`hardcoded format comparison == "go"`}},
		{"conditional branch may assign format", `var f string; if ready { f = repo.Format }; if f == "go" { return }`, []string{`hardcoded format comparison == "go"`}},
		{"nested block assigns a different symbol", `var f string; { f := repo.Format; _ = f }; if f == "go" { return }; f = repo.Format`, nil},
		{"assignment replaces format with business value", `f := repo.Format; f = action; if f == string("go") { return }`, nil},
		{"unrelated converted string", `if action == string("go") { return }`, nil},
		{"shadowed string conversion", `string := func(s string) string { return s }; if repo.Format == string("go") { return }`, nil},
		{"registry dispatch", `registry.Get(repo.Format)`, nil},
		{"non-format comparison and switch", `if value != "proxy" { switch value { case "hosted", "group": } }`, nil},
		{"format value is data", `sink("swift"); fmt.Printf("terraform") // value == "pub"`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", "package example\nfunc f() { "+tt.body+"\n}", 0)
			if err != nil {
				t.Fatal(err)
			}
			got := formatBranches([]*ast.File{file}, names)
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

func TestFormatBranchConstantsFromSiblingFiles(t *testing.T) {
	fset := token.NewFileSet()
	var files []*ast.File
	for _, src := range []string{
		`package fixture
		const (
			helmFormat string = prefix + "helm"
			repeated
		)
		const prefix = ""`,
		`package fixture
		func bad(format string) {
			switch format { case repeated: }
			if format == helmFormat {}
		}
		func good(action string, helmFormat string) {
			if action == repeated {}
			if repo.Format == helmFormat {}
		}`,
	} {
		file, err := parser.ParseFile(fset, "fixture.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	got := formatBranches(files, map[string]bool{"helm": true})
	if len(got) != 2 ||
		got[0].message != `hardcoded format switch case "helm"` ||
		got[1].message != `hardcoded format comparison == "helm"` {
		t.Fatalf("unexpected violations: %v", got)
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
