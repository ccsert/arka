package nexus3

import (
	"bytes"
	"encoding/xml"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type mavenGAV struct {
	Group   string `xml:"groupId"`
	Name    string `xml:"artifactId"`
	Version string `xml:"version"`
}

type mavenPOM struct {
	XMLName      xml.Name `xml:"project"`
	ModelVersion string   `xml:"modelVersion"`
	mavenGAV
	Parent    *mavenGAV `xml:"parent,omitempty"`
	Packaging string    `xml:"packaging,omitempty"`
}

func decodeMavenPOM(b []byte) (mavenGAV, error) {
	var pom mavenPOM
	if err := xml.Unmarshal(b, &pom); err != nil {
		return mavenGAV{}, domain.InvalidInput("invalid Maven POM")
	}
	if pom.Parent != nil {
		if pom.Group == "" {
			pom.Group = pom.Parent.Group
		}
		if pom.Version == "" {
			pom.Version = pom.Parent.Version
		}
	}
	return pom.mavenGAV, nil
}

func mavenRequests(r *http.Request, form *multipart.Form, files []uploadFile) ([]spi.PutAssetRequest, error) {
	gav := mavenGAV{value(form, "maven2.groupId"), value(form, "maven2.artifactId"), value(form, "maven2.version")}
	packaging := value(form, "maven2.packaging")
	generate := value(form, "maven2.generate-pom")
	if generate != "" && generate != "true" && generate != "false" {
		return nil, domain.InvalidInput("invalid maven2.generate-pom value")
	}
	if packaging != "" && !validPart(packaging) {
		return nil, domain.InvalidInput("invalid Maven packaging")
	}
	hasPOM := false
	for _, file := range files {
		if value(form, file.field+".extension") != "pom" || value(form, file.field+".classifier") != "" {
			continue
		}
		if hasPOM || generate == "true" {
			return nil, domain.InvalidInput("only one Maven POM may be supplied or generated")
		}
		hasPOM = true
		pom, err := readPOM(file)
		if err != nil {
			return nil, err
		}
		for _, field := range []struct {
			form *string
			pom  string
		}{
			{&gav.Group, pom.Group}, {&gav.Name, pom.Name}, {&gav.Version, pom.Version},
		} {
			if *field.form != "" && field.pom != *field.form {
				return nil, domain.InvalidInput("Maven POM coordinates disagree with form coordinates")
			}
			*field.form = field.pom
		}
	}
	if !validPart(gav.Name) || !validPart(gav.Version) || len(gav.Group) > 255 {
		return nil, domain.InvalidInput("Maven groupId, artifactId and version are required")
	}
	for part := range strings.SplitSeq(gav.Group, ".") {
		if !validPart(part) {
			return nil, domain.InvalidInput("invalid Maven groupId")
		}
	}
	base := strings.ReplaceAll(gav.Group, ".", "/") + "/" + gav.Name + "/" + gav.Version + "/" + gav.Name + "-" + gav.Version
	requests := make([]spi.PutAssetRequest, 0, len(files)+1)
	paths := make(map[string]bool, len(files))
	for _, file := range files {
		ext, classifier := value(form, file.field+".extension"), value(form, file.field+".classifier")
		if !validPart(ext) || classifier != "" && !validPart(classifier) {
			return nil, domain.InvalidInput("invalid Maven asset extension or classifier")
		}
		stem := base
		if classifier != "" {
			stem += "-" + classifier
		}
		req := file.request(r, form)
		req.RelPath = stem + "." + ext
		if paths[req.RelPath] {
			return nil, domain.InvalidInput("duplicate Maven asset path")
		}
		paths[req.RelPath] = true
		requests = append(requests, req)
	}
	if generate == "true" {
		pom, err := xml.Marshal(mavenPOM{ModelVersion: "4.0.0", mavenGAV: gav, Packaging: packaging})
		if err != nil {
			return nil, domain.Internal("create Maven POM", err)
		}
		requests = append(requests, spi.PutAssetRequest{RelPath: base + ".pom", ContentType: "application/xml", Body: bytes.NewReader(pom)})
	}
	return requests, nil
}

var mavenTimestamp = regexp.MustCompile(`^[0-9]{8}\.[0-9]{6}-[0-9]+`)

func timestampedMavenVariant(stem, base string) (string, bool) {
	suffix, ok := strings.CutPrefix(stem, base)
	if !ok {
		return "", false
	}
	stamp := mavenTimestamp.FindString(suffix)
	return strings.TrimPrefix(suffix, stamp), stamp != ""
}
