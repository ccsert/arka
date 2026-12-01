package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const testChartPath = "charts/widget-1.2.3.tgz"

func TestChartUploadsValidateSizeAndIntegrityBeforeStorage(t *testing.T) {
	chart := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	reader, err := gzip.NewReader(bytes.NewReader(chart))
	if err != nil {
		t.Fatal(err)
	}
	tarBytes, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}

	withTruncatedFile := bytes.NewBuffer(bytes.Clone(tarBytes[:len(tarBytes)-1024]))
	tw := tar.NewWriter(withTruncatedFile)
	if err := tw.WriteHeader(&tar.Header{Name: "widget/values.yaml", Mode: 0600, Size: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, "short"); err != nil {
		t.Fatal(err)
	}
	badCRC := bytes.Clone(chart)
	badCRC[len(badCRC)-8] ^= 1
	oversize := append(bytes.Clone(chart), 0)
	for _, tc := range []struct {
		name   string
		body   []byte
		limit  int64
		status int
	}{
		{"exact compressed limit", chart, int64(len(chart)), http.StatusCreated},
		{"one byte over limit", oversize, int64(len(chart)), http.StatusRequestEntityTooLarge},
		{"gzip missing trailer", chart[:len(chart)-8], maxChartArchiveBytes, http.StatusBadRequest},
		{"gzip bad checksum", badCRC, maxChartArchiveBytes, http.StatusBadRequest},
		{"tar missing terminator block", gzipTestPayload(t, tarBytes[:len(tarBytes)-512]), maxChartArchiveBytes, http.StatusBadRequest},
		{"tar entry truncated after Chart.yaml", gzipTestPayload(t, withTruncatedFile.Bytes()), maxChartArchiveBytes, http.StatusBadRequest},
		{"non-padding data after tar", gzipTestPayload(t, append(bytes.Clone(tarBytes), 'x')), maxChartArchiveBytes, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, entry := range []string{"PUT", "raw POST", "multipart POST", "import"} {
				t.Run(entry, func(t *testing.T) {
					d := New()
					d.archiveLimit = tc.limit
					d.archiveTempDir = t.TempDir()
					t.Setenv("TMPDIR", d.archiveTempDir)
					rt := newMockRuntime()
					repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
					got := runArchiveUpload(t, d, rt, repo, entry, tc.body)
					assertNoChartStagingFiles(t, d.archiveTempDir)
					if got != tc.status {
						t.Fatalf("status = %d, want %d", got, tc.status)
					}
					asset, err := rt.HeadAsset(t.Context(), repo, testChartPath)
					if tc.status == http.StatusCreated {
						if err != nil || asset.SizeBytes != int64(len(chart)) {
							t.Fatalf("stored archive size = %d, err = %v", asset.SizeBytes, err)
						}
					} else if len(rt.assets[repo.ID]) != 0 {
						t.Fatal("rejected archive was stored")
					}
				})
			}
		})
	}
}

func TestCancelledChartArchiveCleansStagingFile(t *testing.T) {
	d := New()
	d.archiveTempDir = t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := cancellingChartReader{cancel: func() {
		files, err := os.ReadDir(d.archiveTempDir)
		if err != nil || len(files) != 1 {
			t.Fatalf("expected an active staging file: %v, %v", files, err)
		}
		cancel()
	}}
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	_, err := d.ImportAsset(ctx, rt, repo, testChartPath, "", body, "")
	if !errors.Is(err, context.Canceled) || len(rt.assets[repo.ID]) != 0 {
		t.Fatalf("cancelled import stored data or returned the wrong error: %v", err)
	}
	assertNoChartStagingFiles(t, d.archiveTempDir)
}

type cancellingChartReader struct{ cancel context.CancelFunc }

func (r cancellingChartReader) Read(p []byte) (int, error) {
	r.cancel()
	return copy(p, "partial chart"), nil
}

func assertNoChartStagingFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging files remain: %v, %v", entries, err)
	}
}

func runArchiveUpload(t *testing.T, d *Driver, rt spi.Runtime, repo domain.Repository, entry string, body []byte) int {
	t.Helper()
	if entry == "import" {
		_, err := d.ImportAsset(t.Context(), rt, repo, testChartPath, "application/gzip", bytes.NewReader(body), "")
		if err == nil {
			return http.StatusCreated
		}
		if de, ok := domain.AsError(err); ok {
			return de.Status
		}
		t.Fatal(err)
	}
	route := testChartPath
	req := httptest.NewRequest(http.MethodPut, "/"+route, bytes.NewReader(body))
	if entry != "PUT" {
		route = "api/charts"
		req = httptest.NewRequest(http.MethodPost, "/"+route, bytes.NewReader(body))
	}
	if entry == "multipart POST" {
		form, contentType := chartMultipart(t, body)
		req = httptest.NewRequest(http.MethodPost, "/"+route, bytes.NewReader(form))
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: route}, rt)
	return rec.Code
}

func TestChartMuseumRejectsOversizedRequestIncludingEpilogue(t *testing.T) {
	chart := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	form, contentType := chartMultipart(t, chart)
	padding := strings.Repeat("x", multipartOverhead+len(chart)-len(form)+1)
	for _, tc := range []struct {
		name       string
		knownSize  bool
		padding    string
		wantStatus int
	}{
		{"known length over limit", true, padding, http.StatusRequestEntityTooLarge},
		{"stream at limit", false, padding[:len(padding)-1], http.StatusCreated},
		{"stream over limit", false, padding, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			d := New()
			d.archiveLimit = int64(len(chart))
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			req := httptest.NewRequest(http.MethodPost, "/api/charts", io.MultiReader(bytes.NewReader(form), strings.NewReader(tc.padding)))
			if tc.knownSize {
				req.ContentLength = int64(len(form) + len(tc.padding))
			}
			req.Header.Set("Content-Type", contentType)
			rec := httptest.NewRecorder()
			d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: "api/charts"}, rt)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusCreated && len(rt.assets[repo.ID]) != 0 {
				t.Fatal("chart from oversized request was stored")
			}
		})
	}
}

func TestChartArchiveUnpackedLimit(t *testing.T) {
	chart := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	const unpackedSize = 4 * 512 // header, file block, and two closing blocks
	if _, err := extractChartMeta(bytes.NewReader(chart), unpackedSize, true); err != nil {
		t.Fatalf("archive at unpacked limit: %v", err)
	}
	_, err := extractChartMeta(bytes.NewReader(chart), unpackedSize-1, true)
	if de, ok := domain.AsError(err); !ok || de.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("archive over unpacked limit = %v", err)
	}
}

func gzipTestPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func chartMultipart(t *testing.T, chart []byte) ([]byte, string) {
	t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	file, err := writer.CreateFormFile("chart", "widget-1.2.3.tgz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(chart); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return form.Bytes(), writer.FormDataContentType()
}
