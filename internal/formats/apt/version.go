package apt

import (
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func compareDebian(a, b string) int {
	ea, a := spi.Epoch(a, ":")
	eb, b := spi.Epoch(b, ":")
	if c := spi.CompareDigits(ea, eb); c != 0 {
		return c
	}
	split := func(v string) (string, string) {
		if i := strings.LastIndexByte(v, '-'); i >= 0 {
			return v[:i], v[i+1:]
		}
		return v, "0"
	}
	ua, ra := split(a)
	ub, rb := split(b)
	if c := comparePart(ua, ub); c != 0 {
		return c
	}
	return comparePart(ra, rb)
}

func comparePart(a, b string) int {
	order := func(s string) int {
		if s == "" {
			return 0
		}
		c := s[0]
		switch {
		case c == '~':
			return -1
		case c >= '0' && c <= '9':
			return 0
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			return int(c)
		default:
			return int(c) + 256
		}
	}
	for a != "" || b != "" {
		for order(a) != 0 || order(b) != 0 {
			if d := order(a) - order(b); d != 0 {
				return d
			}
			a, b = a[1:], b[1:]
		}
		ar, br := strings.TrimLeft(a, "0123456789"), strings.TrimLeft(b, "0123456789")
		if c := spi.CompareDigits(a[:len(a)-len(ar)], b[:len(b)-len(br)]); c != 0 {
			return c
		}
		a, b = ar, br
	}
	return 0
}
