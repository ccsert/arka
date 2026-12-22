package oci

import (
	"cmp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (p listingPage) afterCursor(item string) bool {
	return p.last == "" || p.compare(item, p.last) > 0
}

func (p listingPage) compare(a, b string) int {
	if !p.versionDesc {
		return compareTags(a, b)
	}
	aRank, aVersion := sortableTag(a)
	bRank, bVersion := sortableTag(b)
	if c := cmp.Compare(aRank, bRank); c != 0 {
		return c
	}
	if aRank == 1 {
		if c := spi.ComparePackageSemver(aVersion, bVersion); c != 0 {
			return -c
		}
	}
	// Aliases such as 2, 2.0, 2.0.0 and v2.0.0 can have equal
	// precedence. Compare their literal labels for a total cursor order.
	return compareTags(a, b)
}

// Latest is a floating alias, not a version. Keep it easy to locate at the
// top, followed by known numeric versions and finally other named tags.
func sortableTag(tag string) (int, string) {
	if strings.EqualFold(tag, "latest") {
		return 0, ""
	}
	v := tag
	if v != "" && (v[0] == 'v' || v[0] == 'V') {
		v = v[1:]
	}
	core, suffix, hasSuffix := strings.Cut(v, "-")
	dots := strings.Count(core, ".")
	if dots < 2 {
		core += strings.Repeat(".0", 2-dots)
	}
	if hasSuffix {
		core += "-" + suffix
	}
	if spi.ValidPackageSemver(core) {
		return 1, core
	}
	return 2, ""
}

// TreeEntryOrder changes only the view of tags for one image, not lexical
// traversal of its ancestors, named sub-images, or explicit storage objects.
func (*Driver) TreeEntryOrder(prefix string) spi.AssetTreeOrder {
	image, ok := strings.CutPrefix(strings.TrimSuffix(prefix, "/"), tagManifestPrefix)
	if !ok || !imageNameRe.MatchString(image) {
		return nil
	}
	return compareTreeTag
}

func compareTreeTag(a, b spi.AssetTreeEntry) int {
	x, af := strings.CutPrefix(a.Key, "f:")
	y, bf := strings.CutPrefix(b.Key, "f:")
	if !af || !bf {
		return cmp.Compare(a.Key, b.Key)
	}
	ra, va := sortableTag(x)
	rb, vb := sortableTag(y)
	if c := cmp.Compare(ra, rb); c != 0 {
		return c
	}
	if ra == 1 {
		if c := spi.ComparePackageSemver(va, vb); c != 0 {
			return -c
		}
	}
	if ra == 2 {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
	}
	return cmp.Compare(x, y)
}
