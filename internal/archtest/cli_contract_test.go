package archtest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/apigen"
	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func TestGeneratedGoSDKFreshness(t *testing.T) {
	artifacts, err := apigen.Generate(readFile(t, "../../api/openapi.json"), "../../pkg/api")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"openapi_gen.go", "operations_gen.go"} {
		if !bytes.Equal(artifacts[name], readFile(t, filepath.Join("../../pkg/client", name))) {
			t.Errorf("%s is out of date; run make client-gen", name)
		}
	}
}

func TestGoSDKHasNoHandwrittenManagementRoutes(t *testing.T) {
	const dir = "../../pkg/client"
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_gen.go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source := readFile(t, filepath.Join(dir, name))
		if bytes.Contains(source, []byte(`"/api/v1`)) || bytes.Contains(source, []byte("`/api/v1")) {
			t.Errorf("%s contains a handwritten management route", name)
		}
	}
}

func TestGoSDKOperationCoverage(t *testing.T) {
	contract := contractOperations(t)
	typ := reflect.TypeFor[*client.Client]()
	ids := make([]string, 0, len(client.Operations))
	for _, op := range client.Operations {
		expected, ok := contract[op.OperationID]
		if !ok {
			t.Errorf("SDK catalog contains unknown operation %q", op.OperationID)
			continue
		}
		if op.Method != expected.method || op.Path != expected.path {
			t.Errorf("%s catalog route is %s %s, expected %s %s", op.OperationID, op.Method, op.Path, expected.method, expected.path)
		}
		if _, ok := typ.MethodByName(apigen.MethodName(op.OperationID)); !ok {
			t.Errorf("SDK lacks an exported method for %s", op.OperationID)
		}
		ids = append(ids, op.OperationID)
		delete(contract, op.OperationID)
	}
	if !slices.IsSorted(ids) {
		t.Error("SDK catalog is not sorted by operation ID")
	}
	for id := range contract {
		t.Errorf("SDK catalog is missing %s", id)
	}
}

func TestCLIManagementOperationCoverage(t *testing.T) {
	contract := contractOperations(t)
	covered := make(map[string]bool)
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		if ids, ok := cmd.Annotations[cli.OperationAnnotation]; ok {
			if !cmd.Runnable() {
				t.Errorf("%s annotates operation IDs but is not runnable", cmd.CommandPath())
			}
			for id := range strings.SplitSeq(ids, ",") {
				id = strings.TrimSpace(id)
				if _, ok := contract[id]; !ok {
					t.Errorf("%s annotates unknown operation %q", cmd.CommandPath(), id)
				}
				covered[id] = true
			}
		}
		for _, child := range cmd.Commands() {
			visit(child)
		}
	}
	visit(cli.NewRootCmd())
	for id := range contract {
		switch id {
		case "startOIDCLogin", "completeOIDCCallback":
			continue
		}
		if !covered[id] {
			t.Errorf("arkactl has no annotated command for %s", id)
		}
	}
}

type contractRoute struct {
	method, path string
}

func contractOperations(t *testing.T) map[string]contractRoute {
	t.Helper()
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string
		}
	}
	if err := json.Unmarshal(readFile(t, "../../api/openapi.json"), &doc); err != nil {
		t.Fatal(err)
	}
	ops := make(map[string]contractRoute)
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if op.OperationID == "" {
				t.Fatalf("missing operation ID at %s %s", method, path)
			}
			if _, ok := ops[op.OperationID]; ok {
				t.Fatalf("duplicate operation ID %q", op.OperationID)
			}
			ops[op.OperationID] = contractRoute{strings.ToUpper(method), path}
		}
	}
	if len(ops) == 0 {
		t.Fatal("OpenAPI contract contains no operations")
	}
	return ops
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
