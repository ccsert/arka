package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresNexusCutoverCoreFormats(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-m3-cutover-formats", maven.New(), npm.New(), pypi.New(), oci.New())
	matrix := slices.DeleteFunc(nexusMigrationFormatCases(t), func(row migrationFormatCase) bool {
		return !slices.Contains([]string{"maven", "npm", "pypi", "oci"}, row.format)
	})
	for i := range matrix {
		if matrix[i].format != "maven" {
			continue
		}
		const base = "com/acme/demo/1.1-SNAPSHOT/"
		meta := []byte(`<metadata><groupId>com.acme</groupId><artifactId>demo</artifactId><version>1.1-SNAPSHOT</version><versioning><snapshot><timestamp>20261127.120000</timestamp><buildNumber>2</buildNumber></snapshot></versioning></metadata>`)
		jar := matrix[i].assets[0].data
		matrix[i].assets = append(matrix[i].assets,
			sourceMigrationAsset{path: base + "maven-metadata.xml", mediaType: "application/xml", data: meta},
			sourceMigrationAsset{path: base + "demo-1.1-20261127.120000-2.jar", mediaType: "application/java-archive", data: jar})
		matrix[i].checks = append(matrix[i].checks, migrationProtocolCheck{path: base + "maven-metadata.xml", exact: meta},
			migrationProtocolCheck{path: base + "demo-1.1-20261127.120000-2.jar", exact: jar})
	}
	nexus, downloads := serveNexusMigrationMatrix(t, matrix)
	governed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const root = "/service/rest/v1/"
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case root + "security/anonymous":
			_, _ = io.WriteString(w, `{"enabled":false,"userId":"anonymous"}`)
		case root + "security/user-sources", root + "security/realms/active", root + "security/users", root + "security/roles",
			root + "security/privileges", root + "security/content-selectors", root + "routing-rules":
			_, _ = io.WriteString(w, "[]")
		default:
			if name, found := strings.CutPrefix(r.URL.Path, root+"repositories/"); found {
				for _, row := range matrix {
					if name == row.format {
						_ = json.NewEncoder(w).Encode(struct {
							Name    string `json:"name"`
							Format  string `json:"format"`
							Type    string `json:"type"`
							Online  bool   `json:"online"`
							Storage struct {
								WritePolicy string `json:"writePolicy"`
							} `json:"storage"`
						}{Name: name, Format: row.rawFormat, Type: "hosted", Online: true, Storage: struct {
							WritePolicy string `json:"writePolicy"`
						}{"ALLOW"}})
						return
					}
				}
			}
			nexus.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(governed.Close)
	c := f.server(t)
	ctx := f.ctx
	source, err := c.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{Name: "nexus-core-formats", Driver: "nexus3", BaseURL: governed.URL})
	mustV10(t, err)
	for _, row := range matrix {
		t.Run(row.format, func(t *testing.T) {
			for _, asset := range row.assets {
				f.cleanupBlobs(t, asset.data)
			}
			target, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "from-nexus-" + row.format, Format: row.format, Type: "hosted"})
			mustV10(t, err)
			job, err := c.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: row.format, TargetRepoID: target.ID, Cutover: true})
			mustV10(t, err)
			requireVerified := func() api.MigrationCutoverReadinessResponse {
				t.Helper()
				result := waitForMigrationJob(t, ctx, c, job.ID)
				if result.Status != "completed" || result.FailedCount != 0 {
					t.Fatalf("migration job: %+v", result)
				}
				report, err := c.GetMigrationCutoverReadiness(ctx, job.ID, nil)
				mustV10(t, err)
				if report.Verified != 1 || report.Watermark == nil {
					t.Fatalf("readiness: %+v", report)
				}
				return report
			}
			report := requireVerified()
			for _, check := range row.checks {
				assertCutoverProtocol(t, ctx, c, target.Name, check)
			}
			before := downloads.Load()
			_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{Since: report.Watermark})
			mustV10(t, err)
			report = requireVerified()
			if downloads.Load() != before {
				t.Fatalf("repeat pass transferred %d source assets", downloads.Load()-before)
			}
			if row.format == "oci" {
				for _, asset := range row.assets {
					if !strings.HasSuffix(asset.path, "/tag-only") {
						continue
					}
					id, err := domain.ParseRepoID(target.ID)
					mustV10(t, err)
					plan, err := oci.New().PlanMigrationAsset(spi.RemoteAsset{Path: asset.path, SHA256: sha256Hex(asset.data)})
					mustV10(t, err)
					if len(plan.DigestAliases) != 1 {
						t.Fatalf("expected one required OCI digest alias: %+v", plan)
					}
					alias := plan.DigestAliases[0]
					mustV10(t, f.store.DeleteAssetByPath(ctx, id, alias))
					out, err := c.VerifyMigrationParity(ctx, source.ID, api.VerifyMigrationRequest{SourceRepoName: row.format, TargetRepoID: target.ID})
					mustV10(t, err)
					if out.ReadyForCutover || !slices.Contains(out.MissingSample, alias) {
						t.Fatalf("missing digest alias passed verification: %+v", out)
					}
					_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{Since: report.Watermark})
					mustV10(t, err)
					requireVerified()
					if downloads.Load() != before+1 {
						t.Fatalf("repair transferred %d source assets; want one", downloads.Load()-before)
					}
				}
			}
		})
	}
}

func assertCutoverProtocol(t *testing.T, ctx context.Context, c *client.Client, repo string, check migrationProtocolCheck) {
	t.Helper()
	p := "/repository/" + repo + "/" + check.path
	if path, found := strings.CutPrefix(check.path, "/v2/"); found {
		p = "/v2/" + repo + "/" + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+p, nil)
	mustV10(t, err)
	req.Header.Set("Authorization", "Bearer "+c.Token)
	response, err := http.DefaultClient.Do(req)
	mustV10(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	mustV10(t, err)
	if response.StatusCode != http.StatusOK || check.exact != nil && !bytes.Equal(body, check.exact) {
		t.Fatalf("%s response: HTTP %d, %q", p, response.StatusCode, body)
	}
	if check.mediaType != "" && !strings.HasPrefix(response.Header.Get("Content-Type"), check.mediaType) {
		t.Fatalf("%s content type %q, want %q", p, response.Header.Get("Content-Type"), check.mediaType)
	}
	for _, snippet := range check.contains {
		if !bytes.Contains(body, []byte(snippet)) {
			t.Fatalf("%s response omitted %q: %s", p, snippet, body)
		}
	}
}
