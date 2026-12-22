package spi

import (
	"regexp"
	"strings"
)

// Fallback for package formats using dotted numeric releases.
// Protocol-specific nonstandard versions remain ordered by update time.
var presentationVersion = regexp.MustCompile(`^[vV]?(0|[1-9][0-9]*)(?:\.(0|[1-9][0-9]*))?(?:\.(0|[1-9][0-9]*))?(?:\.(0|[1-9][0-9]*))?(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func normalizedPresentationVersion(v string) string {
	if len(v) > 256 {
		return ""
	}
	m := presentationVersion.FindStringSubmatch(v)
	if len(m) == 0 {
		return ""
	}
	parts := m[1:5]
	for i := range parts {
		if parts[i] == "" {
			parts[i] = "0"
		}
	}
	base := strings.Join(parts, ".")
	if m[5] != "" {
		pre := strings.Split(m[5], ".")
		for i, s := range pre {
			if isDecimal(s) {
				pre[i] = strings.TrimLeft(s, "0")
				if pre[i] == "" {
					pre[i] = "0"
				}
			}
		}
		base += "-" + strings.Join(pre, ".")
	}
	return base
}
