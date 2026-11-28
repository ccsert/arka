package core

import "testing"

func TestDirectoryDeletePrefix(t *testing.T) {
	for _, prefix := range []string{"", "/", "///", " ", "../bar", "foo/../bar", "foo/./bar", "foo//bar", "foo/%2e%2e/bar", "foo\\bar", "foo/\x00bar"} {
		if _, err := directoryPrefix(prefix); err == nil {
			t.Errorf("unsafe prefix %q accepted", prefix)
		}
	}
	for _, prefix := range []string{"foo/bar", "/foo/bar/", "///foo/bar//"} {
		if got, err := directoryPrefix(prefix); err != nil || got != "foo/bar" {
			t.Errorf("prefix %q normalized to %q: %v", prefix, got, err)
		}
	}
}
