package pub

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type pubspec map[string]any

func specFromArchive(body io.Reader) (pubspec, error) {
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, domain.InvalidInput("invalid Pub archive gzip")
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 1<<30))
	for {
		header, err := tr.Next()
		if err != nil {
			return nil, domain.InvalidInput("Pub archive is missing pubspec.yaml")
		}
		if strings.TrimPrefix(header.Name, "./") == "pubspec.yaml" {
			if header.Size > 1<<20 {
				return nil, domain.InvalidInput("pubspec.yaml exceeds the size limit")
			}
			return readPubspec(tr)
		}
	}
}

func scalar(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
	}
	if len(raw) >= 2 && raw[0] == '"' {
		if value, err := strconv.Unquote(raw); err == nil {
			return value
		}
	}
	return raw
}

func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote == '"' && c == '\\' {
			i++
			continue
		}
		switch {
		case quote == c:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			if i == 0 || strings.ContainsRune(" :{[,", rune(line[i-1])) {
				quote = c
			}
		case quote == 0 && c == '#' && (i == 0 || line[i-1] == ' '):
			return strings.TrimRight(line[:i], " ")
		}
	}
	return line
}

type yamlLine struct {
	indent int
	text   string
}

func readPubspec(body io.Reader) (pubspec, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var lines []yamlLine
	for scanner.Scan() {
		raw := scanner.Text()
		trimmed := strings.TrimLeft(raw, " ")
		if strings.HasPrefix(trimmed, "\t") {
			return nil, domain.InvalidInput("tab indentation in pubspec.yaml")
		}
		lines = append(lines, yamlLine{indent: len(raw) - len(trimmed), text: trimmed})
	}
	if err := scanner.Err(); err != nil {
		return nil, domain.InvalidInput("invalid pubspec.yaml")
	}
	out := pubspec{}
	for i := 0; i < len(lines); {
		line := lines[i]
		i++
		if line.indent != 0 {
			continue
		}
		key, val, ok := yamlPair(line.text)
		if !ok {
			continue
		}
		start := i
		for i < len(lines) && (lines[i].indent > 0 || strings.TrimSpace(lines[i].text) == "") {
			i++
		}
		switch key {
		case "name", "version", "description", "homepage", "repository", "publish_to":
			out[key] = yamlValue(val, lines[start:i])
		case "environment", "dependencies", "dev_dependencies":
			if val != "" {
				parsed, ok := flowMapping(val)
				if !ok {
					return nil, domain.InvalidInput("unsupported pubspec mapping")
				}
				out[key] = parsed
			} else {
				out[key] = blockMapping(lines[start:i], 0)
			}
		}
	}
	name, _ := out["name"].(string)
	version, _ := out["version"].(string)
	if !namePattern.MatchString(name) || !versionPattern.MatchString(version) {
		return nil, domain.InvalidInput("pubspec.yaml requires a package name and semantic version")
	}
	return out, nil
}

func yamlPair(line string) (string, string, bool) {
	key, val, ok := strings.Cut(stripComment(line), ":")
	key = scalar(key)
	return key, strings.TrimSpace(val), ok && key != ""
}

func blockMapping(lines []yamlLine, depth int) pubspec {
	out := pubspec{}
	if depth >= 16 {
		return out
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		i++
		key, val, ok := yamlPair(line.text)
		if !ok {
			continue
		}
		start := i
		for i < len(lines) && (lines[i].indent > line.indent || strings.TrimSpace(lines[i].text) == "") {
			i++
		}
		if val == "" && i > start {
			child := blockMapping(lines[start:i], depth+1)
			if len(child) > 0 {
				out[key] = child
				continue
			}
		}
		if value, ok := flowMapping(val); ok {
			out[key] = value
		} else if val == "" {
			out[key] = nil
		} else {
			out[key] = yamlValue(val, lines[start:i])
		}
	}
	return out
}

func flowMapping(raw string) (pubspec, bool) {
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return nil, false
	}
	text := strings.TrimSpace(raw[1 : len(raw)-1])
	out := pubspec{}
	var quote byte
	start := 0
	for i := 0; i <= len(text); i++ {
		if i < len(text) {
			c := text[i]
			switch {
			case quote == '"' && c == '\\':
				i++
			case quote != 0 && quote == c:
				quote = 0
			case quote == 0 && (c == '\'' || c == '"'):
				quote = c
			}
			if c != ',' || quote != 0 {
				continue
			}
		}
		if part := strings.TrimSpace(text[start:i]); part != "" {
			key, val, ok := yamlPair(part)
			if !ok {
				return nil, false
			}
			out[key] = scalar(val)
		}
		start = i + 1
	}
	return out, quote == 0
}

func yamlValue(raw string, body []yamlLine) string {
	if raw == "" || (raw[0] != '>' && raw[0] != '|') || len(raw) > 2 {
		return scalar(raw)
	}
	var lines []string
	for _, line := range body {
		lines = append(lines, line.text)
	}
	delim := "\n"
	if raw[0] == '>' {
		delim = " "
	}
	return strings.TrimSpace(strings.Join(lines, delim))
}

func storeArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, coord *spi.Coordinate, body io.Reader, sha string, publish bool) (domain.Asset, error) {
	file, _, cleanup, err := spi.SpoolPackage(body, maxArchive)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	spec, err := specFromArchive(file)
	if err != nil {
		return domain.Asset{}, err
	}
	name, version := spec["name"].(string), spec["version"].(string)
	if coord != nil && (name != coord.Name || version != coord.Version) {
		return domain.Asset{}, domain.InvalidInput("pubspec.yaml identity differs from the archive path")
	}
	coord = &spi.Coordinate{Name: name, Version: version}
	rel := archivePath(name, version)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return domain.Asset{}, err
	}
	actual := fmt.Sprintf("%x", digest.Sum(nil))
	if sha != "" && !strings.EqualFold(sha, actual) {
		return domain.Asset{}, domain.ChecksumMismatch("Pub package checksum mismatch")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	var asset domain.Asset
	if publish {
		ctx = spi.ProtocolAssetContext(ctx, rt, repo, rel)
	}
	request := spi.PutAssetRequest{Repository: repo, RelPath: rel, ContentType: "application/gzip", Body: file,
		Coordinate: coord, ExpectedSHA256: actual}
	if preparer, ok := rt.(spi.AssetPreparer); ok {
		return storePreparedArchive(ctx, rt, preparer, request, spec, publish)
	}
	err = spi.WithRepositoryAssetLock(ctx, rt, repo, rel, func(ctx context.Context) error {
		existing, err := rt.HeadAsset(ctx, repo, rel)
		if err == nil {
			if existing.SHA256 != actual {
				return domain.Conflict("Pub package version already exists")
			}
			asset = existing
		} else if domain.IsCode(err, domain.ErrCodeNotFound) {
			asset, err = rt.PutAsset(ctx, request)
			if err != nil {
				return err
			}
		} else {
			return err
		}
		if !publish || existing.Path == "" {
			return saveVersion(ctx, rt, repo, asset, coord, spec)
		}
		if _, err := rt.HeadAsset(ctx, repo, rel+".json"); domain.IsCode(err, domain.ErrCodeNotFound) {
			return saveVersion(ctx, rt, repo, asset, coord, spec)
		} else {
			return err
		}
	})
	return asset, err
}

func storePreparedArchive(ctx context.Context, rt spi.Runtime, preparer spi.AssetPreparer, req spi.PutAssetRequest, spec pubspec, publish bool) (asset domain.Asset, err error) {
	repo, rel := req.Repository, req.RelPath
	observed, err := rt.HeadAsset(ctx, repo, rel)
	var commitArchive func(context.Context) (domain.Asset, error)
	switch {
	case err == nil:
		if observed.SHA256 != req.ExpectedSHA256 {
			return asset, domain.Conflict("Pub package version already exists")
		}
	case domain.IsCode(err, domain.ErrCodeNotFound):
		commitArchive, err = preparer.PrepareAsset(ctx, req)
		if err != nil {
			return asset, err
		}
	default:
		return asset, err
	}

	var commitVersion func(context.Context) (domain.Asset, error)
	var observedMetadata domain.Asset
	if commitArchive == nil {
		observedMetadata, err = rt.HeadAsset(ctx, repo, rel+".json")
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return asset, err
		}
	}
	if !publish || observedMetadata.ID.IsZero() {
		versionAsset := observed
		if commitArchive != nil {
			versionAsset = domain.Asset{Path: rel, SHA256: req.ExpectedSHA256, CreatedAt: time.Now().UTC()}
		}
		published := versionAsset.CreatedAt.UTC().Format(time.RFC3339Nano)
		if !observedMetadata.ID.IsZero() {
			// The committed sidecar holds the publication time for this
			// version. Reimport must not regenerate it from another clock.
			data, err := readPublicationSidecar(ctx, rt, repo, rel+".json")
			if err != nil {
				return asset, err
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != observedMetadata.SHA256 {
				return asset, domain.Conflict("Pub metadata changed during preparation")
			}
			var prior versionInfo
			if json.Unmarshal(data, &prior) == nil && prior.SHA256 == observed.SHA256 && prior.Version == req.Coordinate.Version {
				if _, err := time.Parse(time.RFC3339Nano, prior.Published); err == nil {
					published = prior.Published
				}
			}
		}
		metadata, err := versionRequest(repo, versionAsset, req.Coordinate, spec, published)
		if err != nil {
			return asset, err
		}
		commitVersion, err = preparer.PrepareAsset(ctx, metadata)
		if err != nil {
			return asset, err
		}
	}

	// Both blobs are registered. The lock protects only the identity checks
	// and the atomic archive and metadata catalog writes.
	err = spi.WithRepositoryAssetLock(ctx, rt, repo, rel, func(ctx context.Context) error {
		current, err := rt.HeadAsset(ctx, repo, rel)
		switch {
		case err == nil:
			if current.SHA256 != req.ExpectedSHA256 {
				return domain.Conflict("Pub package version already exists")
			}
			asset = current
			if current.ID != observed.ID {
				// A concurrent publisher may have committed both assets.
				_, err := rt.HeadAsset(ctx, repo, rel+".json")
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					return domain.Conflict("Pub package changed during publication")
				}
				return err
			}
		case domain.IsCode(err, domain.ErrCodeNotFound) && commitArchive != nil:
			asset, err = commitArchive(ctx)
			if err != nil {
				return err
			}
		case domain.IsCode(err, domain.ErrCodeNotFound):
			return domain.Conflict("Pub package changed during publication")
		default:
			return err
		}
		if publish && commitArchive == nil {
			_, err := rt.HeadAsset(ctx, repo, rel+".json")
			if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		if commitVersion == nil {
			return domain.Conflict("Pub metadata changed during publication")
		}
		if !publish && !observedMetadata.ID.IsZero() {
			current, err := rt.HeadAsset(ctx, repo, rel+".json")
			if err == nil && current.SHA256 != observedMetadata.SHA256 {
				return domain.Conflict("Pub metadata changed during publication")
			}
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		_, err = commitVersion(ctx)
		return err
	})
	return asset, err
}

func readPublicationSidecar(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string) ([]byte, error) {
	_, body, err := rt.GetAsset(spi.WithInternalAssetRead(ctx), repo, path)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return spi.ReadArchiveMetadata(body)
}

func saveVersion(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset, coord *spi.Coordinate, spec pubspec) error {
	return saveVersionWithTime(ctx, rt, repo, asset, coord, spec, asset.CreatedAt.UTC().Format(time.RFC3339Nano))
}

func saveVersionWithTime(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset, coord *spi.Coordinate, spec pubspec, published string) error {
	req, err := versionRequest(repo, asset, coord, spec, published)
	if err != nil {
		return err
	}
	_, err = rt.PutAsset(ctx, req)
	return err
}

func versionRequest(repo domain.Repository, asset domain.Asset, coord *spi.Coordinate, spec pubspec, published string) (spi.PutAssetRequest, error) {
	item := versionInfo{Version: coord.Version, Pubspec: spec, SHA256: asset.SHA256, Published: published}
	body, err := json.Marshal(item)
	if err != nil {
		return spi.PutAssetRequest{}, err
	}
	return spi.PutAssetRequest{Repository: repo, RelPath: asset.Path + ".json", ContentType: mediaType, Body: bytes.NewReader(body), Coordinate: coord}, nil
}
