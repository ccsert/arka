package nexus3

import (
	"encoding/base64"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

type repository struct {
	Name       string   `json:"name"`
	Format     string   `json:"format"`
	Type       string   `json:"type"`
	URL        string   `json:"url"`
	Attributes struct{} `json:"attributes"`
}

type asset struct {
	ID             string     `json:"id"`
	Repository     string     `json:"repository"`
	Format         string     `json:"format"`
	Path           string     `json:"path"`
	DownloadURL    string     `json:"downloadUrl"`
	ContentType    string     `json:"contentType"`
	FileSize       int64      `json:"fileSize"`
	LastModified   time.Time  `json:"lastModified"`
	LastDownloaded *time.Time `json:"lastDownloaded"`
	Checksum       checksum   `json:"checksum"`
}
type checksum struct {
	SHA1   string `json:"sha1,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	SHA512 string `json:"sha512,omitempty"`
	MD5    string `json:"md5,omitempty"`
}

type component struct {
	ID         string  `json:"id"`
	Repository string  `json:"repository"`
	Format     string  `json:"format"`
	Group      string  `json:"group"`
	Name       string  `json:"name"`
	Version    string  `json:"version"`
	Assets     []asset `json:"assets"`
}

type page[T any] struct {
	Items             []T     `json:"items"`
	ContinuationToken *string `json:"continuationToken"`
}

func (a *adapter) mapAsset(hit spi.CatalogAsset) asset {
	relativePath := hit.Asset.Path
	if hit.Repository.Format == "raw" || hit.Repository.Format == "maven" && hit.Repository.Type == domain.RepoTypeHosted {
		relativePath = "/" + strings.TrimLeft(relativePath, "/")
	}
	return asset{
		ID:         contentID('a', hit.Repository.ID, hit.Asset.ID.UUID),
		Repository: hit.Repository.Name, Format: wireFormat(hit.Repository.Format), Path: relativePath,
		DownloadURL: a.kernel.BaseURL() + a.kernel.CatalogDownloadPath(hit),
		ContentType: hit.Asset.ContentType, FileSize: hit.Asset.SizeBytes, LastModified: hit.Asset.UpdatedAt, LastDownloaded: hit.Asset.LastDownloadedAt,
		Checksum: checksum{SHA1: hit.Asset.SHA1, SHA256: hit.Asset.SHA256, SHA512: hit.Asset.SHA512, MD5: hit.Asset.MD5},
	}
}

func (a *adapter) mapComponent(hits []spi.CatalogAsset) component {
	hit := hits[0]
	kind, id := byte('s'), hit.Asset.ID.UUID
	if hit.ArtifactID != nil {
		kind, id = 'c', hit.ArtifactID.UUID
	}
	result := component{
		ID: contentID(kind, hit.Repository.ID, id), Repository: hit.Repository.Name, Format: wireFormat(hit.Repository.Format),
		Group: hit.Namespace, Name: hit.Name, Version: hit.Version, Assets: make([]asset, 0, len(hits)),
	}
	if hit.Repository.Format == "raw" {
		result.Name = "/" + strings.TrimLeft(hit.Asset.Path, "/")
		result.Group = path.Dir(result.Name)
		result.Version = ""
	}
	for _, hit := range hits {
		result.Assets = append(result.Assets, a.mapAsset(hit))
	}
	return result
}

func wireFormat(format string) string {
	switch format {
	case "maven":
		return "maven2"
	case "oci":
		return "docker"
	default:
		return format
	}
}

func coreFormat(format string) string {
	switch format {
	case "maven2":
		return "maven"
	case "docker":
		return "oci"
	default:
		return format
	}
}

func contentID(kind byte, repo domain.RepoID, id uuid.UUID) string {
	var raw [34]byte
	raw[0], raw[1] = 1, kind
	copy(raw[2:18], repo.UUID[:])
	copy(raw[18:], id[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func parseContentID(raw string, component bool) (domain.RepoID, spi.AssetSelection, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	invalid := &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusUnprocessableEntity, Message: "invalid content ID"}
	if err != nil || len(b) != 34 || b[0] != 1 {
		return domain.RepoID{}, spi.AssetSelection{}, invalid
	}
	repo := domain.RepoID{UUID: uuid.UUID(b[2:18])}
	id := uuid.UUID(b[18:])
	if repo.IsZero() || id == uuid.Nil {
		return domain.RepoID{}, spi.AssetSelection{}, invalid
	}
	switch {
	case !component && b[1] == 'a':
		return repo, spi.AssetSelection{AssetID: domain.AssetID{UUID: id}}, nil
	case component && b[1] == 's':
		return repo, spi.AssetSelection{AssetID: domain.AssetID{UUID: id}, Standalone: true}, nil
	case component && b[1] == 'c':
		return repo, spi.AssetSelection{ArtifactID: domain.ArtifactID{UUID: id}}, nil
	default:
		return domain.RepoID{}, spi.AssetSelection{}, invalid
	}
}
