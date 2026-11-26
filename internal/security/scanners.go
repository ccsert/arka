package security

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const scannerOutputLimit = 32 << 20

type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > scannerOutputLimit-b.Len() {
		return 0, errors.New("scanner output exceeds configured limit")
	}
	return b.Buffer.Write(p)
}

func scanCLI(ctx context.Context, scanner, file string) ([]domain.VulnerabilityFinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	switch scanner {
	case "trivy":
		cmd = exec.CommandContext(ctx, "trivy", "fs", "--format", "json", "--scanners", "vuln", "--", file)
	case "grype":
		cmd = exec.CommandContext(ctx, "grype", "-o", "json", "--from", "file", file)
	default:
		return nil, domain.InvalidInput("unsupported scanner driver")
	}
	cmd.WaitDelay = 2 * time.Second
	var output boundedOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s scanner failed: %w", scanner, err)
	}
	if scanner == "trivy" {
		return parseTrivy(output.Bytes())
	}
	return parseGrype(output.Bytes())
}

func severity(raw string) domain.Severity {
	sev := domain.Severity(strings.ToLower(raw))
	if sev.Rank() == 0 {
		return domain.SeverityUnknown
	}
	return sev
}

func parseTrivy(raw []byte) ([]domain.VulnerabilityFinding, error) {
	var result struct {
		SchemaVersion int
		Results       []struct {
			Vulnerabilities []struct {
				VulnerabilityID, PkgName, InstalledVersion, FixedVersion, Title, PrimaryURL, Severity string
			}
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse Trivy findings: %w", err)
	}
	if result.SchemaVersion <= 0 && result.Results == nil {
		return nil, errors.New("invalid Trivy report")
	}
	findings := []domain.VulnerabilityFinding{}
	for _, target := range result.Results {
		for _, v := range target.Vulnerabilities {
			if v.VulnerabilityID == "" {
				return nil, errors.New("Trivy vulnerability is missing its identifier")
			}
			findings = append(findings, domain.VulnerabilityFinding{ID: v.VulnerabilityID, Severity: severity(v.Severity), Package: v.PkgName, InstalledVersion: v.InstalledVersion, FixedVersion: v.FixedVersion, Title: v.Title, URL: v.PrimaryURL})
		}
	}
	return findings, nil
}

func parseGrype(raw []byte) ([]domain.VulnerabilityFinding, error) {
	var result struct {
		Matches []struct {
			Vulnerability struct {
				ID, Severity, Description, DataSource string
				Fix                                   struct{ Versions []string }
			}
			Artifact struct{ Name, Version string }
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse Grype findings: %w", err)
	}
	if result.Matches == nil {
		return nil, errors.New("invalid Grype report")
	}
	findings := make([]domain.VulnerabilityFinding, 0, len(result.Matches))
	for _, match := range result.Matches {
		v := match.Vulnerability
		if v.ID == "" {
			return nil, errors.New("Grype vulnerability is missing its identifier")
		}
		findings = append(findings, domain.VulnerabilityFinding{ID: v.ID, Severity: severity(v.Severity), Package: match.Artifact.Name, InstalledVersion: match.Artifact.Version,
			FixedVersion: strings.Join(v.Fix.Versions, ", "), Title: v.Description, URL: v.DataSource})
	}
	return findings, nil
}

var fixtureMarker = regexp.MustCompile(`ARKA-TEST-CVE-(CRITICAL|HIGH|MEDIUM|LOW|UNKNOWN)-([0-9]{4}-[0-9]{4,12})\b`)

func scanBuiltin(ctx context.Context, file, assetPath, digest string, sboms []domain.AssetSBOM) ([]domain.VulnerabilityFinding, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	findings := []domain.VulnerabilityFinding{}
	seen := map[string]bool{}
	add := func(f domain.VulnerabilityFinding) {
		key := f.ID + ":" + string(f.Severity)
		if !seen[key] {
			seen[key] = true
			findings = append(findings, f)
		}
	}
	inspect := func(raw []byte, complete bool) {
		for _, match := range fixtureMarker.FindAllSubmatchIndex(raw, -1) {
			if !complete && match[1] == len(raw) {
				continue
			}
			add(domain.VulnerabilityFinding{ID: "CVE-" + string(raw[match[4]:match[5]]),
				Severity: severity(string(raw[match[2]:match[3]])), Title: "Arka test advisory"})
		}
		if complete {
			for _, component := range fixtureComponents(raw) {
				add(component)
			}
		}
	}
	for _, doc := range sboms {
		if doc.SHA256 == digest {
			inspect(doc.Document, true)
		}
	}
	inspect([]byte(assetPath), true)
	// Limit inflation and scan raw bytes in bounded chunks. Overlapping chunks keep
	// markers intact when they straddle reads.
	scanReader := func(r io.Reader, limit int64) error {
		r = io.LimitReader(contextReader{ctx, r}, limit)
		block := make([]byte, 64<<10)
		const overlap = 64
		tail := 0
		for {
			n, err := io.ReadFull(r, block[tail:])
			inspect(block[:tail+n], err == io.EOF || err == io.ErrUnexpectedEOF)
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			if err != nil {
				return err
			}
			copy(block, block[len(block)-overlap:])
			tail = overlap
		}
	}
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(strings.ToLower(assetPath), ".json") && stat.Size() <= 8<<20 {
		raw, err := io.ReadAll(io.NewSectionReader(f, 0, stat.Size()))
		if err != nil {
			return nil, err
		}
		inspect(raw, true)
	}
	if err := scanReader(f, stat.Size()); err != nil {
		return nil, err
	}
	if err := scanArchive(f, stat.Size(), assetPath, scanReader); err != nil {
		return nil, err
	}
	return findings, nil
}

func scanArchive(f *os.File, size int64, path string, inspect func(io.Reader, int64) error) error {
	const (
		maxArchiveEntries    = 512
		maxArchiveEntryBytes = 1 << 20
		maxArchiveTotalBytes = 32 << 20
	)
	var totalBytes int64
	var entries int
	boundedInspect := func(r io.Reader) error {
		if entries >= maxArchiveEntries || totalBytes >= maxArchiveTotalBytes {
			return nil
		}
		entries++
		remaining := min(int64(maxArchiveEntryBytes), maxArchiveTotalBytes-totalBytes)
		lr := &io.LimitedReader{R: r, N: remaining}
		err := inspect(lr, remaining)
		totalBytes += remaining - lr.N
		return err
	}

	path = strings.ToLower(path)
	switch {
	case strings.HasSuffix(path, ".zip") || strings.HasSuffix(path, ".jar") || strings.HasSuffix(path, ".whl") || strings.HasSuffix(path, ".nupkg"):
		z, err := zip.NewReader(f, size)
		if err != nil {
			return err
		}
		for _, entry := range z.File {
			if entries >= maxArchiveEntries || totalBytes >= maxArchiveTotalBytes {
				break
			}
			if !archiveMetadata(entry.Name) {
				continue
			}
			rc, err := entry.Open()
			if err != nil {
				return err
			}
			err = boundedInspect(rc)
			rc.Close()
			if err != nil {
				return err
			}
		}
	case strings.HasSuffix(path, ".tar") || strings.HasSuffix(path, ".tgz") || strings.HasSuffix(path, ".tar.gz"):
		var src io.Reader = io.NewSectionReader(f, 0, size)
		if strings.HasSuffix(path, "gz") {
			r, err := gzip.NewReader(src)
			if err != nil {
				return err
			}
			defer r.Close()
			src = r
		}
		tr := tar.NewReader(io.LimitReader(src, 128<<20))
		for {
			if entries >= maxArchiveEntries || totalBytes >= maxArchiveTotalBytes {
				break
			}
			header, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if archiveMetadata(header.Name) {
				if err := boundedInspect(tr); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func archiveMetadata(name string) bool {
	name = strings.ToLower(filepath.Base(name))
	return strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".toml") ||
		name == "metadata" || name == "pkg-info" || name == "requirements.txt"
}

// fixtureComponents recognizes a synthetic dependency used in reproducible
// package, SBOM, and archive fixtures.
func fixtureComponents(raw []byte) []domain.VulnerabilityFinding {
	type component struct {
		Name, Version, VersionInfo string
	}
	var document struct {
		component
		Packages, Components []component
	}
	if json.Unmarshal(raw, &document) != nil {
		return nil
	}
	components := append(document.Packages, document.Components...)
	components = append(components, document.component)
	for _, entry := range components {
		version := entry.Version
		if version == "" {
			version = entry.VersionInfo
		}
		if entry.Name == "arka-demo-vulnerable" && version == "1.0.0" {
			return []domain.VulnerabilityFinding{{
				ID: "CVE-2026-0003", Severity: domain.SeverityHigh, Package: entry.Name,
				InstalledVersion: version, FixedVersion: "1.0.1", Title: "Arka test dependency advisory",
			}}
		}
	}
	return nil
}
