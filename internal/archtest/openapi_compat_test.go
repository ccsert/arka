package archtest

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type openAPIObject = map[string]any

func TestOpenAPIV1GAContract(t *testing.T) {
	data, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var document openAPIObject
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	paths := openAPIChild(document, "paths")
	schemas := openAPIChild(openAPIChild(document, "components"), "schemas")
	required := map[string]string{
		"health": "get", "ready": "get", "overview": "get", "formats": "get",
		"repositories": "get", "search": "get", "storage-pools": "get", "jobs": "get", "teams": "get",
		"auth/login": "post", "auth/me": "get", "auth/oidc/providers": "get", "auth/ldap/providers": "get",
		"migrations/sources": "get", "migrations/sources/{id}/verify": "post",
		"security/signing-keys": "get", "webhooks": "get", "audits": "get",
	}
	proxyPassword := openAPIChild(openAPIChild(openAPIChild(schemas, "UpstreamConfigInput"), "properties"), "proxyPassword")
	if proxyPassword["writeOnly"] != true {
		t.Error("UpstreamConfigInput.proxyPassword must be write-only")
	}
	const prefix = "/api/v1/"
	for path, method := range required {
		if openAPIChild(openAPIChild(paths, prefix+path), method) == nil {
			t.Errorf("required GA operation missing: %s %s%s", method, prefix, path)
		}
	}

	for path, value := range paths {
		segments := strings.Split(path, "/")
		operations, _ := value.(openAPIObject)
		selectorPreview := path == prefix+"security/content-selectors/preview" && len(operations) == 1 && openAPIChild(operations, "post")["operationId"] == "previewContentSelector"
		if !strings.HasPrefix(path, prefix) || !selectorPreview && (slices.Contains(segments, "preview") || slices.Contains(segments, "previews")) {
			t.Errorf("path is outside the GA v1 contract: %s", path)
		}
		for method, value := range operations {
			operation, _ := value.(openAPIObject)
			// Follow response references even if their schema names look like requests.
			checkOpenAPISecrets(t, document, operation["responses"], method+" "+path, make(map[string]bool), true)
		}
	}
	for name, value := range schemas {
		if strings.HasSuffix(name, "List") {
			schema, _ := value.(openAPIObject)
			props := openAPIChild(schema, "properties")
			required, _ := schema["required"].([]any)
			for _, field := range []string{"items", "total"} {
				if props[field] == nil || !slices.Contains(required, any(field)) {
					t.Errorf("%s must require %s", name, field)
				}
			}
		}
		request := strings.HasSuffix(name, "Request") &&
			(strings.HasPrefix(name, "Upsert") || strings.HasPrefix(name, "Create"))
		if !request {
			checkOpenAPISecrets(t, document, value, name, make(map[string]bool), false)
		}
	}
}

func checkOpenAPISecrets(t *testing.T, document openAPIObject, value any, location string, visited map[string]bool, response bool) {
	t.Helper()
	switch node := value.(type) {
	case openAPIObject:
		for property, definition := range openAPIChild(node, "properties") {
			switch strings.ToLower(property) {
			case "proxypassword":
				schema, _ := definition.(openAPIObject)
				if response || schema["writeOnly"] != true {
					t.Errorf("%s exposes forbidden property %q", location, property)
				}
			case "passwordhash", "tokenhash", "clientsecret", "bindpassword", "privatekeypem":
				t.Errorf("%s exposes forbidden property %q", location, property)
			}
		}
		if ref, ok := node["$ref"].(string); ok && !visited[ref] {
			visited[ref] = true
			if !strings.HasPrefix(ref, "#/") {
				t.Errorf("%s has an unverified external reference %q", location, ref)
			} else {
				var target any = document
				for _, segment := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
					parent, _ := target.(openAPIObject)
					target = parent[strings.NewReplacer("~1", "/", "~0", "~").Replace(segment)]
				}
				if target == nil {
					t.Errorf("%s has an unresolved reference %q", location, ref)
				} else {
					checkOpenAPISecrets(t, document, target, location+" -> "+ref, visited, response)
				}
			}
		}
		for key, child := range node {
			// Only inspect schema structure, not example payloads and default values.
			if key != "example" && key != "examples" && key != "default" {
				checkOpenAPISecrets(t, document, child, location, visited, response)
			}
		}
	case []any:
		for _, item := range node {
			checkOpenAPISecrets(t, document, item, location, visited, response)
		}
	}
}

func openAPIChild(object openAPIObject, key string) openAPIObject {
	child, _ := object[key].(openAPIObject)
	return child
}
