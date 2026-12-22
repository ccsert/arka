package cargo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	maxSparseIndexBytes     = 8 << 20
	maxSparseIndexLineBytes = 4 << 20
)

type indexDep struct {
	Name            string   `json:"name"`
	Req             string   `json:"req"`
	Features        []string `json:"features"`
	Optional        bool     `json:"optional"`
	DefaultFeatures bool     `json:"default_features"`
	Target          *string  `json:"target"`
	Kind            string   `json:"kind"`
	Registry        *string  `json:"registry,omitempty"`
	Package         *string  `json:"package,omitempty"`
}

type indexEntry struct {
	raw         json.RawMessage
	Name        string              `json:"name"`
	Vers        string              `json:"vers"`
	Deps        []indexDep          `json:"deps"`
	Cksum       string              `json:"cksum"`
	Features    map[string][]string `json:"features"`
	Features2   map[string][]string `json:"features2,omitempty"`
	Yanked      bool                `json:"yanked"`
	Links       *string             `json:"links,omitempty"`
	V           int                 `json:"v,omitempty"`
	RustVersion *string             `json:"rust_version,omitempty"`
}

func buildIndexEntry(meta publishMetadata, cksum string) indexEntry {
	deps := make([]indexDep, 0, len(meta.Deps))
	for _, dep := range meta.Deps {
		feats := dep.Features
		if feats == nil {
			feats = []string{}
		}
		kind := dep.Kind
		if kind == "" {
			kind = "normal"
		}
		entryDep := indexDep{
			Name:            dep.Name,
			Req:             dep.VersionReq,
			Features:        feats,
			Optional:        dep.Optional,
			DefaultFeatures: dep.DefaultFeatures,
			Target:          dep.Target,
			Kind:            kind,
			Registry:        dep.Registry,
		}
		if dep.ExplicitNameInToml != nil && *dep.ExplicitNameInToml != "" {
			pkg := dep.Name
			entryDep.Name = *dep.ExplicitNameInToml
			entryDep.Package = &pkg
		}
		deps = append(deps, entryDep)
	}
	feats := meta.Features
	if feats == nil {
		feats = map[string][]string{}
	}
	entry := indexEntry{
		Name:        meta.Name,
		Vers:        meta.Vers,
		Deps:        deps,
		Cksum:       cksum,
		Features:    feats,
		Features2:   meta.Features2,
		Yanked:      false,
		Links:       meta.Links,
		RustVersion: meta.RustVersion,
	}
	if len(meta.Features2) > 0 {
		entry.V = 2
	}
	return entry
}

func (d *Driver) readLocalIndexEntries(ctx context.Context, repo domain.Repository, indexPath string, rt spi.Runtime) ([]indexEntry, error) {
	asset, rc, err := rt.GetAsset(ctx, repo, indexPath)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxSparseIndexBytes+1))
	if err != nil {
		return nil, domain.StorageError("read Cargo sparse index", err)
	}
	if asset.SizeBytes > 0 && len(raw) <= maxSparseIndexBytes && int64(len(raw)) != asset.SizeBytes {
		return nil, domain.StorageError("incomplete Cargo sparse index", io.ErrUnexpectedEOF)
	}
	return parseIndexEntries(raw, path.Base(indexPath))
}

func parseIndexEntries(raw []byte, crateName string) ([]indexEntry, error) {
	if len(raw) > maxSparseIndexBytes {
		return nil, domain.Internal("Cargo sparse index exceeds 8 MiB", nil)
	}
	var entries []indexEntry
	versions := make(map[string]struct{})
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64<<10), maxSparseIndexLineBytes+2)
	for line := 1; scanner.Scan(); line++ {
		var entry indexEntry
		data := scanner.Bytes()
		if len(data) > maxSparseIndexLineBytes {
			return nil, domain.Internal(fmt.Sprintf("Cargo sparse index line %d exceeds 4 MiB", line), nil)
		}
		if err := json.Unmarshal(data, &entry); err != nil || !isValidCrateName(entry.Name) || !isValidVersion(entry.Vers) {
			return nil, domain.Internal(fmt.Sprintf("invalid Cargo sparse index line %d", line), err)
		}
		// Sparse index paths are lowercased even when the published crate name is not.
		if !strings.EqualFold(entry.Name, crateName) || strings.TrimSpace(entry.Cksum) == "" {
			return nil, domain.Internal(fmt.Sprintf("invalid crate name or missing checksum in Cargo sparse index line %d", line), nil)
		}
		if _, duplicate := versions[entry.Vers]; duplicate {
			return nil, domain.Internal(fmt.Sprintf("duplicate version in Cargo sparse index line %d", line), nil)
		}
		versions[entry.Vers] = struct{}{}
		entry.raw = bytes.Clone(data)
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, domain.Internal("scan Cargo sparse index (line limit 4 MiB)", err)
	}
	return entries, nil
}

func (e *indexEntry) setYanked(value bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(e.raw, &fields); err != nil {
		return domain.Internal("decode Cargo sparse index entry", err)
	}
	fields["yanked"] = json.RawMessage("false")
	if value {
		fields["yanked"] = json.RawMessage("true")
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return domain.Internal("encode Cargo sparse index entry", err)
	}
	e.Yanked, e.raw = value, raw
	return nil
}

func marshalIndexEntries(entries []indexEntry) ([]byte, error) {
	var buf bytes.Buffer
	for _, entry := range entries {
		line := entry.raw
		if line == nil {
			var err error
			line, err = json.Marshal(entry)
			if err != nil {
				return nil, domain.Internal("encode Cargo sparse index", err)
			}
		}
		if len(line) > maxSparseIndexLineBytes || buf.Len()+len(line)+1 > maxSparseIndexBytes {
			return nil, domain.InvalidInput("Cargo sparse index exceeds size limit (4 MiB per line, 8 MiB total)")
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func putSparseIndex(ctx context.Context, repo domain.Repository, path string, raw []byte, rt spi.Runtime) error {
	_, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:  repo,
		RelPath:     path,
		ContentType: "text/plain; charset=utf-8",
		Body:        bytes.NewReader(raw),
	})
	return err
}

func (*Driver) AssetFacts(asset domain.Asset, art domain.Artifact, read spi.CompanionReader) spi.AssetFacts {
	sparse, err := SparseIndexPath(art.Name)
	if err != nil || art.Version == "" {
		return spi.AssetFacts{}
	}
	entries, err := parseIndexEntries(read("index/"+sparse), art.Name)
	if err == nil {
		for _, e := range entries {
			if e.Vers == art.Version && strings.EqualFold(e.Cksum, asset.SHA256) {
				return spi.AssetFacts{Withdrawn: &e.Yanked}
			}
		}
	}
	return spi.AssetFacts{}
}
