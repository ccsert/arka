package maven

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

const pomMetadataLimit = 2 << 20

type pomMetadata struct {
	XMLName     xml.Name `xml:"project"`
	Name        string   `xml:"name"`
	Description string   `xml:"description"`
	URL         string   `xml:"url"`
	Licenses    []string `xml:"licenses>license>name"`
}

// inspectPOM replays the original bytes for the upload and treats descriptive
// metadata as optional so existing clients can still store arbitrary POM bytes.
func inspectPOM(path string, body io.Reader, coord *spi.Coordinate) (io.Reader, error) {
	if coord == nil || !strings.HasSuffix(path, ".pom") {
		return body, nil
	}
	data, err := io.ReadAll(io.LimitReader(body, pomMetadataLimit+1))
	if err != nil {
		return nil, err
	}
	replay := io.MultiReader(bytes.NewReader(data), body)
	if len(data) > pomMetadataLimit {
		return replay, nil
	}
	var pom pomMetadata
	if xml.Unmarshal(data, &pom) != nil {
		return replay, nil
	}
	attrs := make(map[string]any)
	if json.Unmarshal(coord.Attributes, &attrs) != nil {
		return replay, nil
	}
	attrs["name"] = strings.TrimSpace(pom.Name)
	attrs["description"] = strings.TrimSpace(pom.Description)
	attrs["url"] = strings.TrimSpace(pom.URL)
	licenses := make([]string, 0, len(pom.Licenses))
	for _, name := range pom.Licenses {
		if name = strings.TrimSpace(name); name != "" {
			licenses = append(licenses, name)
		}
	}
	attrs["licenses"] = licenses
	coord.Attributes, _ = json.Marshal(attrs)
	return replay, nil
}
