package nuget

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

const (
	maxPackageBytes = 512 << 20
	maxNuspecBytes  = 2 << 20
)

var (
	packageID  = regexp.MustCompile(`^[a-zA-Z0-9_]+(?:[.-][a-zA-Z0-9_]+)*$`)
	versionRE  = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+){0,3})(-[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?(?:\+[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?$`)
	legacyName = regexp.MustCompile(`^(.+?)\.([0-9]+(?:\.[0-9]+){1,3}(?:-[a-zA-Z0-9.-]+)?(?:\+[a-zA-Z0-9.-]+)?)$`)
)

type dependency struct {
	ID      string `xml:"id,attr" json:"id"`
	Range   string `xml:"version,attr" json:"range,omitempty"`
	Include string `xml:"include,attr" json:"include,omitempty"`
	Exclude string `xml:"exclude,attr" json:"exclude,omitempty"`
}

type dependencyGroup struct {
	TargetFramework string       `xml:"targetFramework,attr" json:"targetFramework,omitempty"`
	Dependencies    []dependency `xml:"dependency" json:"dependencies"`
}

type packageType struct {
	Name string `xml:"name,attr" json:"name"`
}

type metadata struct {
	ID           string            `xml:"id" json:"id"`
	Version      string            `xml:"version" json:"version"`
	Authors      string            `xml:"authors" json:"authors"`
	Description  string            `xml:"description" json:"description"`
	Tags         string            `xml:"tags" json:"tags,omitempty"`
	ProjectURL   string            `xml:"projectUrl" json:"projectUrl,omitempty"`
	License      string            `xml:"license" json:"license,omitempty"`
	LicenseURL   string            `xml:"licenseUrl" json:"licenseUrl,omitempty"`
	Groups       []dependencyGroup `xml:"dependencies>group" json:"dependencyGroups,omitempty"`
	Ungrouped    []dependency      `xml:"dependencies>dependency" json:"dependencies,omitempty"`
	PackageTypes []packageType     `xml:"packageTypes>packageType" json:"packageTypes,omitempty"`
}

func (m metadata) dependencyGroups() []dependencyGroup {
	groups := append([]dependencyGroup{}, m.Groups...)
	if len(m.Ungrouped) > 0 {
		groups = append(groups, dependencyGroup{Dependencies: m.Ungrouped})
	}
	return groups
}

func normalizeVersion(value string) string {
	match := versionRE.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return ""
	}
	numbers := strings.Split(match[1], ".")
	for i, raw := range numbers {
		n, err := strconv.ParseUint(raw, 10, 31)
		if err != nil {
			return ""
		}
		numbers[i] = strconv.FormatUint(n, 10)
	}
	if len(numbers) == 4 && numbers[3] == "0" {
		numbers = numbers[:3]
	}
	for len(numbers) < 3 {
		numbers = append(numbers, "0")
	}
	return strings.Join(numbers, ".") + strings.ToLower(match[2])
}

func compareVersions(a, b string) int {
	ac, apre, _ := strings.Cut(a, "-")
	bc, bpre, _ := strings.Cut(b, "-")
	an, bn := strings.Split(ac, "."), strings.Split(bc, ".")
	for i := range max(len(an), len(bn)) {
		av, bv := "0", "0"
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if cmp := compareNumeric(av, bv); cmp != 0 {
			return cmp
		}
	}
	if apre == "" || bpre == "" {
		return strings.Compare(bpre, apre)
	}
	ap, bp := strings.Split(apre, "."), strings.Split(bpre, ".")
	for i := range min(len(ap), len(bp)) {
		isA, isB := numeric(ap[i]), numeric(bp[i])
		switch {
		case isA && isB:
			if cmp := compareNumeric(ap[i], bp[i]); cmp != 0 {
				return cmp
			}
		case isA:
			return -1
		case isB:
			return 1
		default:
			if cmp := strings.Compare(ap[i], bp[i]); cmp != 0 {
				return cmp
			}
		}
	}
	if len(ap) != len(bp) {
		return len(ap) - len(bp)
	}
	return strings.Compare(a, b)
}

func numeric(s string) bool {
	return strings.Trim(s, "0123456789") == ""
}

func compareNumeric(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

func parseNuspec(raw []byte) (metadata, error) {
	var doc struct {
		XMLName  xml.Name `xml:"package"`
		Metadata metadata `xml:"metadata"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return metadata{}, domain.InvalidInput("invalid NuGet nuspec XML")
	}
	m := doc.Metadata
	m.ID = strings.TrimSpace(m.ID)
	m.Version = normalizeVersion(m.Version)
	if !packageID.MatchString(m.ID) || len(m.ID) > 100 || m.Version == "" {
		return metadata{}, domain.InvalidInput("invalid NuGet package ID or version")
	}
	return m, nil
}

func packageNuspec(reader io.ReaderAt, size int64) (metadata, []byte, error) {
	z, err := zip.NewReader(reader, size)
	if err != nil {
		return metadata{}, nil, domain.InvalidInput("invalid NuGet package ZIP")
	}
	for _, file := range z.File {
		if path.Base(file.Name) != file.Name || !strings.HasSuffix(strings.ToLower(file.Name), ".nuspec") || !file.Mode().IsRegular() {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return metadata{}, nil, domain.InvalidInput("invalid nuspec ZIP entry")
		}
		raw, readErr := io.ReadAll(io.LimitReader(rc, maxNuspecBytes+1))
		_ = rc.Close()
		if readErr != nil || len(raw) > maxNuspecBytes {
			return metadata{}, nil, domain.InvalidInput("invalid or oversized nuspec")
		}
		m, err := parseNuspec(raw)
		return m, raw, err
	}
	return metadata{}, nil, domain.InvalidInput("missing NuGet nuspec")
}

func uploadBody(w http.ResponseWriter, r *http.Request) (io.Reader, error) {
	body := http.MaxBytesReader(w, r.Body, maxPackageBytes+(1<<20))
	r.Body = body
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "multipart/form-data" {
		return body, nil
	}
	multi, err := r.MultipartReader()
	if err != nil {
		return nil, domain.InvalidInput("invalid NuGet multipart body")
	}
	for {
		part, err := multi.NextPart()
		if err != nil {
			return nil, domain.InvalidInput("missing NuGet package in multipart body")
		}
		if part.FileName() != "" || part.FormName() == "package" {
			return part, nil
		}
	}
}

func spoolPackage(body io.Reader) (*os.File, int64, error) {
	f, err := os.CreateTemp("", "arka-nupkg-*")
	if err != nil {
		return nil, 0, domain.StorageError("create NuGet upload spool", err)
	}
	n, err := io.Copy(f, io.LimitReader(body, maxPackageBytes+1))
	if err != nil || n > maxPackageBytes {
		closeSpool(f)
		return nil, 0, domain.InvalidInput("invalid or oversized NuGet package")
	}
	return f, n, nil
}

func closeSpool(f *os.File) {
	_ = f.Close()
	_ = os.Remove(f.Name())
}

func flatPackagePath(id, version string) string {
	return fmt.Sprintf("v3-flatcontainer/%s/%s/%s.%s.nupkg", id, version, id, version)
}

func flatNuspecPath(id, version string) string {
	return fmt.Sprintf("v3-flatcontainer/%s/%s/%s.nuspec", id, version, id)
}

func readNuspec(body io.Reader) (metadata, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxNuspecBytes+1))
	if err != nil {
		return metadata{}, err
	}
	if len(raw) > maxNuspecBytes {
		return metadata{}, domain.InvalidInput("oversized NuGet nuspec")
	}
	return parseNuspec(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
}
