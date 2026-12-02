// Package apigen translates Arka's OpenAPI contract into a Go HTTP client.
package apigen

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type document struct {
	OpenAPI    string
	Paths      map[string]map[string]json.RawMessage
	Components struct {
		Schemas map[string]json.RawMessage
	}
}

type schema struct {
	Ref   string `json:"$ref"`
	Type  string
	Items *schema
}

type content struct {
	Schema schema
}

type parameter struct {
	Name, In, Description string
	Required              bool
	Explode               *bool
	Schema                schema
}

type operation struct {
	OperationID, Summary string
	Tags                 []string
	Parameters           []parameter
	RequestBody          *struct {
		Required bool
		Content  map[string]content
	}
	Responses map[string]struct {
		Content map[string]content
	}

	Method, Path, Input, Output string
	PathParams, QueryParams     []parameter
	SuccessStatus               int
}

var pathParameter = regexp.MustCompile(`\{([^{}]+)\}`)

func readOperations(spec []byte, apiDir string) ([]operation, error) {
	var doc document
	if err := json.Unmarshal(spec, &doc); err != nil {
		return nil, fmt.Errorf("parse OpenAPI: %w", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") || len(doc.Paths) == 0 {
		return nil, fmt.Errorf("expected a nonempty OpenAPI 3.1 document")
	}
	types, err := apiStructs(apiDir)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(doc.Components.Schemas) {
		// Huma owns the RFC 9457 envelope. The transport decodes it into api.ProblemError.
		if name != "ProblemDetail" && !types[name] {
			return nil, fmt.Errorf("JSON schema %q has no exported pkg/api struct", name)
		}
	}
	var operations []operation
	seen := make(map[string]bool)
	for _, path := range sortedKeys(doc.Paths) {
		if !strings.HasPrefix(path, "/api/v1/") {
			return nil, fmt.Errorf("management path outside v1: %s", path)
		}
		for _, method := range sortedKeys(doc.Paths[path]) {
			switch method {
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
			default:
				return nil, fmt.Errorf("unsupported OpenAPI path item %s %s", method, path)
			}
			var op operation
			if err := json.Unmarshal(doc.Paths[path][method], &op); err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			name := MethodName(op.OperationID)
			if !token.IsIdentifier(name) || !ast.IsExported(name) || seen[name] {
				return nil, fmt.Errorf("invalid or duplicate operation ID %q at %s %s", op.OperationID, method, path)
			}
			seen[name] = true
			op.Method, op.Path = strings.ToUpper(method), path
			if err := op.resolve(types, doc.Components.Schemas); err != nil {
				return nil, fmt.Errorf("%s: %w", op.OperationID, err)
			}
			operations = append(operations, op)
		}
	}
	sort.Slice(operations, func(i, j int) bool { return operations[i].OperationID < operations[j].OperationID })
	return operations, nil
}

func (op *operation) resolve(types map[string]bool, schemas map[string]json.RawMessage) error {
	pathParams := make(map[string]parameter)
	queryFields := make(map[string]bool)
	for _, p := range op.Parameters {
		switch p.In {
		case "path":
			if !p.Required || p.Schema.Type != "string" || pathParams[p.Name].Name != "" {
				return fmt.Errorf("invalid path parameter %q", p.Name)
			}
			pathParams[p.Name] = p
		case "query":
			name := fieldName(p.Name)
			if !token.IsIdentifier(name) || !ast.IsExported(name) || queryFields[name] {
				return fmt.Errorf("invalid or duplicate query parameter %q", p.Name)
			}
			queryFields[name] = true
			switch p.Schema.Type {
			case "string", "integer", "number", "boolean":
			case "array":
				if p.Explode == nil || !*p.Explode || p.Schema.Items == nil || p.Schema.Items.Type != "string" {
					return fmt.Errorf("array query parameter %s must use exploded string items", p.Name)
				}
			default:
				return fmt.Errorf("unsupported query type %q for %s", p.Schema.Type, p.Name)
			}
			op.QueryParams = append(op.QueryParams, p)
		default:
			return fmt.Errorf("unsupported parameter %q in %q", p.Name, p.In)
		}
	}
	for _, match := range pathParameter.FindAllStringSubmatch(op.Path, -1) {
		p, ok := pathParams[match[1]]
		if !ok {
			return fmt.Errorf("undeclared path placeholder %q", match[1])
		}
		op.PathParams = append(op.PathParams, p)
		delete(pathParams, p.Name)
	}
	if len(pathParams) > 0 || strings.ContainsAny(pathParameter.ReplaceAllString(op.Path, ""), "{}") {
		return fmt.Errorf("path parameters do not match %s", op.Path)
	}

	if op.RequestBody != nil {
		var err error
		op.Input, err = dto(op.RequestBody.Content, types, schemas)
		if err != nil {
			return fmt.Errorf("request body: %w", err)
		}
	}
	for _, code := range sortedKeys(op.Responses) {
		response := op.Responses[code]
		status, err := strconv.Atoi(code)
		if err != nil || status < 200 || status >= 300 {
			continue
		}
		if op.SuccessStatus != 0 {
			return fmt.Errorf("multiple successful responses")
		}
		op.SuccessStatus = status
		if len(response.Content) > 0 {
			op.Output, err = dto(response.Content, types, schemas)
			if err != nil {
				return fmt.Errorf("response %d: %w", status, err)
			}
		}
	}
	if op.SuccessStatus == 0 {
		return fmt.Errorf("missing successful response")
	}
	return nil
}

func dto(contents map[string]content, types map[string]bool, schemas map[string]json.RawMessage) (string, error) {
	raw := contents["application/json"].Schema.Ref
	name, ok := strings.CutPrefix(raw, "#/components/schemas/")
	if !ok || schemas[name] == nil || !types[name] {
		return "", fmt.Errorf("JSON schema %q must reference an exported pkg/api struct", raw)
	}
	return name, nil
}

func apiStructs(dir string) (map[string]bool, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Go files in %s", dir)
	}
	types := make(map[string]bool)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if file.Name.Name != "api" {
			return nil, fmt.Errorf("%s: expected package api", path)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				decl := spec.(*ast.TypeSpec)
				if _, ok := decl.Type.(*ast.StructType); ok && decl.Name.IsExported() {
					types[decl.Name.Name] = true
				}
			}
		}
	}
	return types, nil
}

// MethodName changes an OpenAPI lowerCamelCase identifier into its Go name.
func MethodName(id string) string {
	if id == "" {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
