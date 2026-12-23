package oci

import (
	"strings"
	"testing"
)

func TestInspectNamedReference(t *testing.T) {
	hash := "sha256:" + strings.Repeat("a", 64)
	descriptor := `{"digest":"` + hash + `"}`
	d := New()
	body := `{"schemaVersion":2,"config":` + descriptor + `,"subject":` + descriptor + `,"layers":[` + strings.Repeat(descriptor+",", 11) + descriptor + `],"manifests":[` + descriptor + `]}`
	got := d.InspectNamedReference([]byte(body))
	if !got.Complete || got.Subject != hash || got.Manifests != 1 || got.Layers != 12 || got.Blobs != 1 || len(got.Digests) != 10 || got.Digests[0] != hash {
		t.Fatal(got)
	}
	for _, raw := range []string{`{}`, `{"schemaVersion":2,"layers":[{"digest":"bad"}]}`, `{"schemaVersion":`} {
		if d.InspectNamedReference([]byte(raw)).Complete {
			t.Fatal(raw)
		}
	}
}
