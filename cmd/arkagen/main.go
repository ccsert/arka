package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ccsert/arka/internal/apigen"
)

func main() {
	spec := flag.String("spec", "api/openapi.json", "OpenAPI 3.1 input file")
	out := flag.String("out", "pkg/client", "SDK output directory")
	apiDir := flag.String("api", "pkg/api", "Directory containing the API DTO declarations")
	flag.Parse()
	if err := run(*spec, *out, *apiDir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(spec, out, apiDir string) error {
	data, err := os.ReadFile(spec)
	if err != nil {
		return err
	}
	files, err := apigen.Generate(data, apiDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"openapi_gen.go", "operations_gen.go"} {
		if err := os.WriteFile(filepath.Join(out, name), files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}
