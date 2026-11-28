package nexus3

import (
	"regexp"
	"testing"

	"github.com/ccsert/arka/internal/security/csel"
)

func TestPortableNexusSelectorEquivalence(t *testing.T) {
	raw := "format == \"maven2\" and (path =^ '/releases/' or path =~ \"^/snapshots/.*\\\\.jar\")"
	converted, err := portableSelector("csel", raw)
	if err != nil {
		t.Fatal(err)
	}
	match, err := csel.Compile(converted)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		format, path string
		want         bool
	}{
		{"maven", "releases/acme/pom.xml", true},
		{"maven", "snapshots/acme/app.jar", true},
		{"maven", "snapshots/acme/app.jar.md5", false},
		{"maven", "snapshots/acme/appxjar", false},
		{"maven", "snapshots/acme/\u2028/app.jar", false},
		{"raw", "releases/acme/pom.xml", false},
		{"maven", "private/app.jar", false},
	} {
		if got := match(test.format, test.path); got != test.want {
			t.Errorf("selector for %q / %q = %v, want %v", test.format, test.path, got, test.want)
		}
	}
}

func TestNexusSelectorAndRoutingRejectUnsupportedGrammar(t *testing.T) {
	for _, test := range []struct{ kind, expression string }{
		{"jexl", "path == '/safe/'"},
		{"csel", "format == 'RAW'"},
		{"csel", "path =~ '/prefix/(?=suffix)'"},
		{"csel", "maven.groupId == 'com.example'"},
		{"csel", "path =^ '/public/' or"},
	} {
		if out, err := portableSelector(test.kind, test.expression); err == nil {
			t.Errorf("accepted %s %q as %q", test.kind, test.expression, out)
		}
	}
	for _, test := range []string{"/public/.*suffix", "/prefix/(?=suffix).*", "/public/.*?.*", "/public/%2E.*"} {
		if out, err := portableRoutingPattern(test); err == nil {
			t.Errorf("accepted routing pattern %q as %q", test, out)
		}
	}
	out, err := portableRoutingPattern("/private/.*")
	if err != nil {
		t.Fatal(err)
	}
	matcher := regexp.MustCompile("\\A(?:" + out + ")\\z")
	if !matcher.MatchString("/private/file?key=value") || matcher.MatchString("/private/file?key=\u0085") || matcher.MatchString("/public/file") {
		t.Fatal("portable routing matcher diverged from Java dot semantics")
	}
}
