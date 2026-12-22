package spi

import (
	"cmp"
	"regexp"
	"strings"
)

// CompareDigits avoids overflow even for imported numeric labels.
func CompareDigits(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func Epoch(v, sep string) (string, string) {
	if n, rest, ok := strings.Cut(v, sep); ok && isDecimal(n) {
		return n, rest
	}
	return "0", v
}

var segments = regexp.MustCompile("[0-9]+|[a-zA-Z]+")

// CompareSegments compares numeric runs as integers. A missing segment
// represents zero. Drivers provide their own qualifier precedence around it.
func CompareSegments(a, b string, rank func(string) int) int {
	x, y := segments.FindAllString(a, -1), segments.FindAllString(b, -1)
	for i := range max(len(x), len(y)) {
		m, n := "0", "0"
		if i < len(x) {
			m = x[i]
		}
		if i < len(y) {
			n = y[i]
		}
		if m == n {
			continue
		}
		am, bn := isDecimal(m), isDecimal(n)
		if am && bn {
			if c := CompareDigits(m, n); c != 0 {
				return c
			}
			continue
		}
		if rank != nil {
			ar, br := 0, 0
			if !am {
				ar = rank(m)
			}
			if !bn {
				br = rank(n)
			}
			if c := cmp.Compare(ar, br); c != 0 {
				return c
			}
			if ar == 0 {
				// A final-release alias has the same weight as a missing zero.
				if am {
					if c := CompareDigits(m, "0"); c != 0 {
						return c
					}
				}
				if bn {
					if c := CompareDigits("0", n); c != 0 {
						return c
					}
				}
				continue
			}
		}
		if am {
			return 1
		}
		if bn {
			return -1
		}
		if c := strings.Compare(m, n); c != 0 {
			return c
		}
	}
	return 0
}
