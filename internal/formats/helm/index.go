package helm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type indexEntry struct {
	APIVersion  string
	AppVersion  string
	Created     string
	Description string
	Digest      string
	Name        string
	URLs        []string
	Version     string
}

func (d *Driver) serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	ctx := r.Context()

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		entries, err := d.collectHostedEntries(ctx, req.Repository, rt)
		if err != nil {
			writeError(w, err)
			return
		}
		yamlBytes := renderIndexYAML(entries)
		writeYAML(w, r, yamlBytes)

	case domain.RepoTypeProxy:
		raw, ok := d.getOrFetchProxyIndex(ctx, req.Repository, rt)
		if !ok {
			http.Error(w, "upstream helm index.yaml not found", http.StatusNotFound)
			return
		}
		// Normalize URLs so clients download through Arka proxy.
		entries := parseIndexYAML(raw)
		if len(entries) > 0 {
			yamlBytes := renderIndexYAML(entries)
			writeYAML(w, r, yamlBytes)
			return
		}
		writeYAML(w, r, raw)

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		merged := make(map[string][]indexEntry)
		seen := make(map[string]struct{})
		addEntries := func(src map[string][]indexEntry) {
			for chartName, list := range src {
				for _, e := range list {
					if e.Name == "" {
						e.Name = chartName
					}
					key := e.Name + "@" + e.Version
					if _, exists := seen[key]; exists {
						continue
					}
					seen[key] = struct{}{}
					merged[e.Name] = append(merged[e.Name], e)
				}
			}
		}

		for _, m := range members {
			switch m.Type {
			case domain.RepoTypeHosted:
				if entries, err := d.collectHostedEntries(ctx, m, rt); err == nil {
					addEntries(entries)
				}
			case domain.RepoTypeProxy:
				if raw, ok := d.getOrFetchProxyIndex(ctx, m, rt); ok {
					addEntries(parseIndexYAML(raw))
				}
			}
		}
		writeYAML(w, r, renderIndexYAML(merged))
	}
}

func (d *Driver) collectHostedEntries(ctx context.Context, repo domain.Repository, rt spi.Runtime) (map[string][]indexEntry, error) {
	entries := make(map[string][]indexEntry)
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, "charts/", func(a domain.Asset) error {
		if !strings.HasPrefix(a.Path, "charts/") || !strings.HasSuffix(a.Path, ".tgz") {
			return nil
		}
		var meta ChartMeta
		if _, rc, err := rt.GetAsset(ctx, repo, a.Path); err == nil {
			raw, readErr := io.ReadAll(io.LimitReader(rc, maxChartArchiveBytes))
			_ = rc.Close()
			if readErr == nil {
				if extracted, parseErr := ExtractChartMeta(raw); parseErr == nil {
					meta = extracted
				}
			}
		}
		if meta.Name == "" || meta.Version == "" {
			name, ver := splitChartFilename(path.Base(a.Path))
			if meta.Name == "" {
				meta.Name = name
			}
			if meta.Version == "" {
				meta.Version = ver
			}
		}
		if meta.Name == "" || meta.Version == "" {
			return nil
		}
		if meta.APIVersion == "" {
			meta.APIVersion = "v2"
		}
		created := a.CreatedAt
		if created.IsZero() {
			created = time.Now().UTC()
		}
		entries[meta.Name] = append(entries[meta.Name], indexEntry{
			APIVersion:  meta.APIVersion,
			AppVersion:  meta.AppVersion,
			Created:     created.UTC().Format(time.RFC3339),
			Description: meta.Description,
			Digest:      a.SHA256,
			Name:        meta.Name,
			URLs:        []string{a.Path},
			Version:     meta.Version,
		})
		return nil
	})
	return entries, err
}

func (d *Driver) getOrFetchProxyIndex(ctx context.Context, repo domain.Repository, rt spi.Runtime) ([]byte, bool) {
	raw, err := spi.ReadProxyAsset(ctx, rt, repo, "index.yaml", spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/x-yaml", MaxBytes: 32 << 20,
	})
	return raw, err == nil
}

func parseIndexYAML(raw []byte) map[string][]indexEntry {
	entries := make(map[string][]indexEntry)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")

	inEntries := false
	chartIndent := -1
	var currentChart string
	var currentEntry *indexEntry
	inURLs := false
	urlsIndent := -1

	flushEntry := func() {
		if currentEntry != nil && currentChart != "" {
			if currentEntry.Name == "" {
				currentEntry.Name = currentChart
			}
			if currentEntry.Version != "" {
				entries[currentChart] = append(entries[currentChart], *currentEntry)
			}
		}
		currentEntry = nil
		inURLs = false
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := countLeadingSpaces(rawLine)

		if !inEntries {
			if indent == 0 && (trimmed == "entries:" || strings.HasPrefix(trimmed, "entries:")) {
				inEntries = true
			}
			continue
		}
		// Another top-level key ends the entries block.
		if indent == 0 {
			flushEntry()
			break
		}

		if inURLs && indent >= urlsIndent && strings.HasPrefix(trimmed, "- ") {
			u := unquoteYAMLScalar(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if u != "" && currentEntry != nil {
				currentEntry.URLs = append(currentEntry.URLs, normalizeIndexChartURL(u))
			}
			continue
		}
		if inURLs && indent <= urlsIndent {
			inURLs = false
		}

		// Detect chart name key under entries:
		if (chartIndent == -1 || indent == chartIndent) && !strings.HasPrefix(trimmed, "-") && strings.HasSuffix(trimmed, ":") {
			flushEntry()
			chartIndent = indent
			currentChart = unquoteYAMLScalar(strings.TrimSuffix(trimmed, ":"))
			continue
		}

		if currentChart == "" {
			continue
		}

		// Start of a new entry list item under currentChart
		if strings.HasPrefix(trimmed, "- ") && (currentEntry == nil || indent <= chartIndent+2) {
			flushEntry()
			currentEntry = &indexEntry{Name: currentChart}
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			applyIndexEntryKV(currentEntry, rest, &inURLs, &urlsIndent, indent+2)
			continue
		}

		if currentEntry != nil {
			applyIndexEntryKV(currentEntry, trimmed, &inURLs, &urlsIndent, indent)
		}
	}
	flushEntry()
	return entries
}

func applyIndexEntryKV(e *indexEntry, kv string, inURLs *bool, urlsIndent *int, indent int) {
	colon := strings.IndexByte(kv, ':')
	if colon <= 0 {
		return
	}
	key := strings.TrimSpace(kv[:colon])
	rawVal := strings.TrimSpace(kv[colon+1:])
	val := unquoteYAMLScalar(rawVal)

	switch key {
	case "apiVersion":
		e.APIVersion = val
	case "appVersion":
		e.AppVersion = val
	case "created":
		e.Created = val
	case "description":
		e.Description = val
	case "digest":
		e.Digest = val
	case "name":
		e.Name = val
	case "version":
		e.Version = val
	case "urls":
		if strings.HasPrefix(rawVal, "[") && strings.HasSuffix(rawVal, "]") {
			inner := strings.TrimSpace(rawVal[1 : len(rawVal)-1])
			if inner != "" {
				for _, item := range strings.Split(inner, ",") {
					if u := unquoteYAMLScalar(strings.TrimSpace(item)); u != "" {
						e.URLs = append(e.URLs, normalizeIndexChartURL(u))
					}
				}
			}
		} else {
			*inURLs = true
			*urlsIndent = indent
		}
	}
}

func normalizeIndexChartURL(u string) string {
	base := path.Base(strings.TrimSpace(u))
	if strings.HasSuffix(base, ".tgz") {
		return "charts/" + base
	}
	return u
}

func renderIndexYAML(entries map[string][]indexEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("apiVersion: v1\n")
	if len(entries) == 0 {
		buf.WriteString("entries: {}\n")
	} else {
		buf.WriteString("entries:\n")
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			list := make([]indexEntry, len(entries[name]))
			copy(list, entries[name])
			// Sort newest version first (descending semver).
			sort.Slice(list, func(i, j int) bool {
				return compareSemver(list[i].Version, list[j].Version) > 0
			})
			fmt.Fprintf(&buf, "  %s:\n", formatYAMLKey(name))
			for _, e := range list {
				apiVer := e.APIVersion
				if apiVer == "" {
					apiVer = "v2"
				}
				fmt.Fprintf(&buf, "  - apiVersion: %s\n", yamlQuote(apiVer))
				if e.AppVersion != "" {
					fmt.Fprintf(&buf, "    appVersion: %s\n", yamlQuote(e.AppVersion))
				}
				if e.Created != "" {
					fmt.Fprintf(&buf, "    created: %s\n", yamlQuote(e.Created))
				}
				if e.Description != "" {
					fmt.Fprintf(&buf, "    description: %s\n", yamlQuote(e.Description))
				}
				if e.Digest != "" {
					fmt.Fprintf(&buf, "    digest: %s\n", yamlQuote(e.Digest))
				}
				fmt.Fprintf(&buf, "    name: %s\n", yamlQuote(e.Name))
				urls := e.URLs
				if len(urls) == 0 {
					urls = []string{fmt.Sprintf("charts/%s-%s.tgz", e.Name, e.Version)}
				}
				buf.WriteString("    urls:\n")
				for _, u := range urls {
					fmt.Fprintf(&buf, "    - %s\n", u)
				}
				fmt.Fprintf(&buf, "    version: %s\n", yamlQuote(e.Version))
			}
		}
	}
	fmt.Fprintf(&buf, "generated: %s\n", yamlQuote(time.Now().UTC().Format(time.RFC3339)))
	return buf.Bytes()
}

func formatYAMLKey(k string) string {
	if chartNameRe.MatchString(k) {
		return k
	}
	return yamlQuote(k)
}

func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func unquoteYAMLScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	// Strip inline comment on unquoted value
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func countLeadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func writeYAML(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/x-yaml")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
