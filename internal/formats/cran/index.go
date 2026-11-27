package cran

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type description map[string]string

var indexFields = []string{"Package", "Version", "Depends", "Imports", "LinkingTo", "Suggests", "Enhances", "License", "License_is_FOSS", "License_restricts_use", "OS_type", "Archs", "MD5sum", "NeedsCompilation", "File"}

func parseDCF(data []byte) ([]description, error) {
	var result []description
	current := description{}
	field := ""
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), spi.PackageMetadataLimit)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if len(current) > 0 {
				result = append(result, current)
			}
			current, field = description{}, ""
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if field == "" {
				return nil, domain.InvalidInput("CRAN DCF continuation without a field")
			}
			value := strings.TrimSpace(line)
			if value != "" {
				current[field] += " " + value
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || !spi.ValidPackagePart(key) || strings.ContainsRune(line, '\r') {
			return nil, domain.InvalidInput("invalid CRAN DCF field")
		}
		field = key
		current[field] = strings.TrimSpace(value)
	}
	if len(current) > 0 {
		result = append(result, current)
	}
	return result, scanner.Err()
}

func readUpstreamIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel string) ([]description, error) {
	data, err := spi.ReadPackageMetadata(ctx, rt, repo, rel)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		if plain, ok := strings.CutSuffix(rel, ".gz"); ok {
			rel = plain
		} else {
			rel += ".gz"
		}
		data, err = spi.ReadPackageMetadata(ctx, rt, repo, rel)
	}
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(rel, ".gz") && bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, domain.UpstreamError("invalid compressed CRAN index", err)
		}
		defer gz.Close()
		data, err = spi.ReadArchiveMetadata(gz)
		if err != nil {
			return nil, domain.UpstreamError("invalid compressed CRAN index", err)
		}
	}
	return parseDCF(data)
}

func (d *Driver) serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	prefix := path.Dir(rel) + "/"
	preferred := ".tar.gz"
	if strings.HasPrefix(prefix, "bin/macosx/") {
		preferred = ".tgz"
	} else if strings.HasPrefix(prefix, "bin/") {
		preferred = ".zip"
	}
	entries := map[string]description{}
	seen := map[string]bool{}
	for _, member := range members {
		add := func(p string, item description) error {
			key := item["Package"] + "_" + item["Version"]
			if seen[key] {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, p)
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[key] = true
				return nil
			}
			if visible {
				seen[key] = true
				entries[key] = item
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			items, err := readUpstreamIndex(ctx, rt, member, rel)
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			for _, item := range items {
				filename := item["File"]
				if filename == "" {
					filename = item["Package"] + "_" + item["Version"] + preferred
				}
				if !spi.ValidPackagePart(filename) {
					continue
				}
				p, c, err := d.ParsePath(prefix + filename)
				if err != nil || c == nil || extension(p) == "" || c.Name != item["Package"] || c.Version != item["Version"] {
					continue
				}
				if err := add(p, item); err != nil {
					return err
				}
			}
			continue
		}
		err := spi.WalkRepositoryAssets(ctx, rt, member.ID, prefix, func(a domain.Asset) error {
			clean, c, err := d.ParsePath(a.Path)
			if err != nil || c == nil || path.Dir(clean)+"/" != prefix || extension(clean) == "" {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, clean)
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[c.Name+"_"+c.Version] = true
				return nil
			}
			if err != nil || !visible {
				return err
			}
			data, err := spi.ReadStoredPackageMetadata(ctx, rt, member, clean+".description.json")
			if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				return nil
			}
			if err != nil {
				return err
			}
			var item description
			if err := json.Unmarshal(data, &item); err != nil {
				return err
			}
			item["MD5sum"] = a.MD5
			if extension(clean) != preferred {
				item["File"] = path.Base(clean)
			}
			return add(clean, item)
		})
		if err != nil {
			return err
		}
	}
	var order []string
	for key := range entries {
		order = append(order, key)
	}
	slices.Sort(order)
	var out strings.Builder
	for _, key := range order {
		for _, field := range indexFields {
			if value := entries[key][field]; value != "" {
				out.WriteString(field + ": " + value + "\n")
			}
		}
		out.WriteByte('\n')
	}
	if !strings.HasSuffix(rel, ".gz") {
		spi.ServePackageData(w, r, "text/plain; charset=utf-8", []byte(out.String()))
		return nil
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write([]byte(out.String())); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	spi.ServePackageData(w, r, "application/gzip", compressed.Bytes())
	return nil
}
