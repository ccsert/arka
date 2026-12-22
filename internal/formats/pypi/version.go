package pypi

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

var pep440 = regexp.MustCompile(`^v?(?:([0-9]+)!)?([0-9]+(?:\.[0-9]+)*)(?:[-._]?(a|alpha|b|beta|rc|c|pre|preview)[-._]?([0-9]*))?(?:-([0-9]+)|[-._]?(post|rev|r)[-._]?([0-9]*))?(?:[-._]?(dev)[-._]?([0-9]*))?(?:\+([a-z0-9]+(?:[-._][a-z0-9]+)*))?$`)

func comparePython(a, b string) int {
	x, y := pep440.FindStringSubmatch(strings.ToLower(a)), pep440.FindStringSubmatch(strings.ToLower(b))
	if x == nil || y == nil {
		return cmp.Compare(len(x), len(y))
	}
	if c := spi.CompareDigits(x[1], y[1]); c != 0 {
		return c
	}
	if c := spi.CompareSegments(x[2], y[2], nil); c != 0 {
		return c
	}
	pre := func(m []string) int {
		switch m[3] {
		case "a", "alpha":
			return 1
		case "b", "beta":
			return 2
		case "rc", "c", "pre", "preview":
			return 3
		}
		if m[8] != "" && m[5] == "" && m[6] == "" {
			return 0
		}
		return 4
	}
	if c := cmp.Compare(pre(x), pre(y)); c != 0 {
		return c
	}
	if c := spi.CompareDigits(x[4], y[4]); c != 0 {
		return c
	}
	if (x[5]+x[6] == "") != (y[5]+y[6] == "") {
		if x[5]+x[6] == "" {
			return -1
		}
		return 1
	}
	if c := spi.CompareDigits(x[5]+x[7], y[5]+y[7]); c != 0 {
		return c
	}
	if c := strings.Compare(y[8], x[8]); c != 0 {
		return c
	}
	if c := spi.CompareDigits(x[9], y[9]); c != 0 {
		return c
	}
	local := func(v string) []string {
		return strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	}
	l, r := local(x[10]), local(y[10])
	for i := range min(len(l), len(r)) {
		ln, rn := strings.Trim(l[i], "0123456789") == "", strings.Trim(r[i], "0123456789") == ""
		if ln != rn {
			if ln {
				return 1
			}
			return -1
		}
		if ln {
			if c := spi.CompareDigits(l[i], r[i]); c != 0 {
				return c
			}
		} else if c := strings.Compare(l[i], r[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(l), len(r))
}
