package maven

import "testing"

func TestParsePath(t *testing.T) {
	d := New()

	clean, coord, err := d.ParsePath("/com/acme/demo/1.2.3/demo-1.2.3.jar")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if clean != "com/acme/demo/1.2.3/demo-1.2.3.jar" {
		t.Fatalf("unexpected clean path: %s", clean)
	}
	if coord == nil || coord.Namespace != "com.acme" || coord.Name != "demo" || coord.Version != "1.2.3" {
		t.Fatalf("unexpected coordinate: %+v", coord)
	}

	// Sidecar checksums should not create standalone coordinates.
	clean2, coord2, err := d.ParsePath("com/acme/demo/1.2.3/demo-1.2.3.jar.sha1")
	if err != nil || clean2 != "com/acme/demo/1.2.3/demo-1.2.3.jar.sha1" || coord2 != nil {
		t.Fatalf("expected nil coordinate for sidecar checksum, got (%q, %+v, %v)", clean2, coord2, err)
	}

	// Path traversal must be rejected.
	if _, _, err := d.ParsePath("com/acme/../secret/1.0/x.jar"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
}
