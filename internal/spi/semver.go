package spi

import (
	"cmp"
	"regexp"
	"strings"
)

var semanticVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?(?:\+[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?$`)

func ValidPackageSemver(version string) bool {
	if !semanticVersion.MatchString(version) {
		return false
	}
	base, _, _ := strings.Cut(version, "+")
	_, pre, hasPre := strings.Cut(base, "-")
	if hasPre {
		for part := range strings.SplitSeq(pre, ".") {
			if len(part) > 1 && part[0] == '0' && isDecimal(part) {
				return false
			}
		}
	}
	return true
}

func isDecimal(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// ComparePackageSemver compares already validated semantic versions.
func ComparePackageSemver(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	coreA, preA, hasPreA := strings.Cut(a, "-")
	coreB, preB, hasPreB := strings.Cut(b, "-")
	numeric := func(a, b string) int {
		if c := cmp.Compare(len(a), len(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	}
	partsA, partsB := strings.Split(coreA, "."), strings.Split(coreB, ".")
	for i := range min(len(partsA), len(partsB)) {
		if c := numeric(partsA[i], partsB[i]); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(len(partsA), len(partsB)); c != 0 {
		return c
	}
	if hasPreA != hasPreB {
		if hasPreA {
			return -1
		}
		return 1
	}
	partsA, partsB = strings.Split(preA, "."), strings.Split(preB, ".")
	for i := range min(len(partsA), len(partsB)) {
		an, bn := isDecimal(partsA[i]), isDecimal(partsB[i])
		var c int
		switch {
		case an && bn:
			c = numeric(partsA[i], partsB[i])
		case an:
			c = -1
		case bn:
			c = 1
		default:
			c = strings.Compare(partsA[i], partsB[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(partsA), len(partsB))
}
