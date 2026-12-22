package spi

import (
	"cmp"
	"context"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// CatalogPresentation describes stored paths, independently of protocol routing.
// An absent classifier keeps every file visible. Compare returns positive for a newer label.
type CatalogPresentation struct {
	Classify       func(string) AssetRole
	Compare        func(string, string) int
	CompareVariant func(string, string) int
	FileAttributes bool
}

type CatalogPresenter interface{ Presentation() CatalogPresentation }

func PresentationFor(driver FormatDriver) CatalogPresentation {
	if p, ok := driver.(CatalogPresenter); ok {
		return p.Presentation()
	}
	return CatalogPresentation{}
}

type AssetRole string

const (
	Primary  AssetRole = "primary"
	Variant  AssetRole = "variant"
	Metadata AssetRole = "metadata"
	Index    AssetRole = "index"
	Evidence AssetRole = "evidence"
	Internal AssetRole = "internal"
)

func (p CatalogPresentation) Role(path string, override string) AssetRole {
	if override != "" {
		return AssetRole(override)
	}
	if p.Classify != nil {
		return p.Classify(path)
	}
	return Primary
}

func (r AssetRole) IsCompanion() bool { return r != Primary && r != Variant }

func (r AssetRole) Rank() int {
	switch r {
	case Primary:
		return 0
	case Variant:
		return 1
	case Metadata:
		return 2
	case Evidence:
		return 3
	default:
		return 4
	}
}

func Archives(other AssetRole, suffixes ...string) func(string) AssetRole {
	return func(path string) AssetRole {
		for _, suffix := range suffixes {
			if strings.HasSuffix(path, suffix) {
				return Primary
			}
		}
		return other
	}
}

// CompareLabels sorts labels newest first. Unknown labels use visible update time.
func (p CatalogPresentation) CompareLabels(a, b string) int {
	if a == b {
		return 0
	}
	if len(a) > 256 {
		a = ""
	}
	if len(b) > 256 {
		b = ""
	}
	if a == "" || b == "" {
		return -strings.Compare(a, b)
	}
	if p.Compare != nil {
		return -p.Compare(a, b)
	}
	return -CompareRelease(a, b)
}

func CompareRelease(a, b string) int {
	av, bv := normalizedPresentationVersion(a), normalizedPresentationVersion(b)
	if av == "" || bv == "" {
		return strings.Compare(av, bv)
	}
	return ComparePackageSemver(av, bv)
}

// CompareFiles puts companion files after all downloadable releases and
// chooses the main archive before other variants within the same release.
func (p CatalogPresentation) CompareFiles(av, bv, ap, bp string, ar, br AssetRole) int {
	if ar.IsCompanion() != br.IsCompanion() {
		return cmp.Compare(ar.Rank(), br.Rank())
	}
	if c := p.CompareLabels(av, bv); c != 0 {
		return c
	}
	if c := cmp.Compare(ar.Rank(), br.Rank()); c != 0 {
		return c
	}
	if p.CompareVariant != nil {
		return -p.CompareVariant(ap, bp)
	}
	return 0
}

func (p CatalogPresentation) TreeOrder(prefix string) AssetTreeOrder {
	return func(a, b AssetTreeEntry) int {
		if strings.HasPrefix(a.Key, "d:") != strings.HasPrefix(b.Key, "d:") {
			return cmp.Compare(a.Key, b.Key)
		}
		if strings.HasPrefix(a.Key, "f:") {
			ap, bp := prefix+strings.TrimPrefix(a.Key, "f:"), prefix+strings.TrimPrefix(b.Key, "f:")
			if c := p.CompareFiles(a.Version, b.Version, ap, bp, p.Role(ap, ""), p.Role(bp, "")); c != 0 {
				return c
			}
		} else if c := p.CompareLabels(a.Version, b.Version); c != 0 {
			return c
		}
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	}
}

type ArtifactBrowse struct {
	Query, Namespace, Name string
	Group                  bool
	Allow                  func(string) bool
	Presentation           CatalogPresentation
	Limit, Offset          int
}
type VisibleArtifactStore interface {
	BrowseArtifacts(context.Context, domain.RepoID, ArtifactBrowse) ([]domain.Artifact, int64, error)
}

type AssetBrowse struct {
	Prefix        string
	ArtifactID    *domain.ArtifactID
	Allow         func(string) bool
	Presentation  CatalogPresentation
	Limit, Offset int
}

func Unversioned(string, string) int { return 0 }
