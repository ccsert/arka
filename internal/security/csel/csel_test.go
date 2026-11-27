package csel

import (
	"strings"
	"testing"
)

func TestPortableProfile(t *testing.T) {
	p, err := Compile(`format == 'maven2' && (path =~ "/a/.*\\.jar" or path =^ '/src/') || path == "/README"`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		format, path string
		allow        bool
	}{{"maven", "a/pkg.jar", true}, {"maven", "a/pkg.jar.exe", false}, {"maven2", "src/x", true}, {"raw", "README", true}, {"raw", "src/x", false}} {
		if p(tc.format, tc.path) != tc.allow {
			t.Fatal(tc)
		}
	}
	for _, s := range []string{"x == 'a'", "path.fn()", "path == true", "not path == 'x'", `path =~ '(?=x)'`, strings.Repeat("(", 65) + "path == 'x'" + strings.Repeat(")", 65), strings.Repeat("x", 8193), strings.Repeat("path == 'x' || ", 300) + "path == 'x'"} {
		if _, err := Compile(s); err == nil {
			t.Fatal(s)
		}
	}
}
