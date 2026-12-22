package rpm

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

var evrTokens = regexp.MustCompile(`[0-9]+|[A-Za-z]+|[~^]`)

func compareEVR(a, b string) int {
	ea, a := spi.Epoch(a, ":")
	eb, b := spi.Epoch(b, ":")
	if c := spi.CompareDigits(ea, eb); c != 0 {
		return c
	}
	va, ra, _ := strings.Cut(a, "-")
	vb, rb, _ := strings.Cut(b, "-")
	if c := rpmCompare(va, vb); c != 0 {
		return c
	}
	return rpmCompare(ra, rb)
}

func rpmCompare(a, b string) int {
	rank := func(s string) int {
		switch s {
		case "~":
			return -1
		case "":
			return 0
		case "^":
			return 1
		}
		if s[0] <= '9' {
			return 3
		}
		return 2
	}
	x, y := evrTokens.FindAllString(a, -1), evrTokens.FindAllString(b, -1)
	for i := range max(len(x), len(y)) {
		m, n := "", ""
		if i < len(x) {
			m = x[i]
		}
		if i < len(y) {
			n = y[i]
		}
		if c := cmp.Compare(rank(m), rank(n)); c != 0 {
			return c
		}
		if rank(m) == 3 {
			if c := spi.CompareDigits(m, n); c != 0 {
				return c
			}
		} else if c := strings.Compare(m, n); c != 0 {
			return c
		}
	}
	return 0
}
