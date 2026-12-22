package conda

import (
	"cmp"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func validCondaVersion(v string) bool {
	_, rest := spi.Epoch(v, "!")
	return spi.ValidPackagePart(rest)
}

func compareBuild(a, b string) int {
	x, xok := identityFromFilename("", path.Base(a))
	y, yok := identityFromFilename("", path.Base(b))
	if xok != yok {
		if xok {
			return 1
		}
		return -1
	}
	if !xok {
		return 0
	}
	return cmp.Compare(x.BuildNumber, y.BuildNumber)
}

func compareConda(a, b string) int {
	ea, a := spi.Epoch(a, "!")
	eb, b := spi.Epoch(b, "!")
	if c := spi.CompareDigits(ea, eb); c != 0 {
		return c
	}
	va, la, _ := strings.Cut(strings.ToLower(a), "+")
	vb, lb, _ := strings.Cut(strings.ToLower(b), "+")
	rank := func(s string) int {
		switch s {
		case "dev":
			return -2
		case "post":
			return 1
		}
		return -1
	}
	if c := spi.CompareSegments(va, vb, rank); c != 0 {
		return c
	}
	return spi.CompareSegments(la, lb, rank)
}
