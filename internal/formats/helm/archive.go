package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	maxChartArchiveBytes  = 128 << 20
	maxChartUnpackedBytes = 512 << 20
	maxChartYAMLBytes     = 2 << 20
	multipartOverhead     = 1 << 20
)

func (d *Driver) compressedArchiveLimit() int64 {
	if d.archiveLimit > 0 {
		return d.archiveLimit
	}
	return maxChartArchiveBytes
}

func (d *Driver) serveChartMuseumUpload(w http.ResponseWriter, r *http.Request, repo domain.Repository, rt spi.Runtime) {
	var body io.Reader = r.Body
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		limit := d.compressedArchiveLimit() + multipartOverhead
		if r.ContentLength > limit {
			writeError(w, chartSizeError("multipart chart upload exceeds the request size limit"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		err := r.ParseMultipartForm(0)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if err != nil {
			writeError(w, multipartChartError(err))
			return
		}
		// The multipart parser can stop at the final boundary. Apply the request
		// limit to the epilogue as well, including on chunked requests.
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			writeError(w, multipartChartError(err))
			return
		}
		file, _, err := r.FormFile("chart")
		if err != nil {
			writeError(w, domain.InvalidInput("missing multipart form field 'chart'"))
			return
		}
		defer file.Close()
		body = file
	}

	asset, err := d.storeChartArchive(r.Context(), repo, body, "", strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")), rt)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"saved":true}`))
}

func multipartChartError(err error) error {
	var limitErr *http.MaxBytesError
	if errors.As(err, &limitErr) || errors.Is(err, multipart.ErrMessageTooLarge) {
		return chartSizeError("multipart chart upload exceeds the request size limit")
	}
	return domain.InvalidInput("invalid multipart/form-data payload")
}

func chartSizeError(message string) *domain.Error {
	return &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge, Message: message}
}

func (d *Driver) storeChartArchive(ctx context.Context, repo domain.Repository, body io.Reader, contentType, expectedSHA256 string, rt spi.Runtime) (domain.Asset, error) {
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, err
	}
	file, err := os.CreateTemp(d.archiveTempDir, "arka-helm-chart-*")
	if err != nil {
		return domain.Asset{}, domain.StorageError("create Helm chart staging file", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	limit := d.compressedArchiveLimit()
	n, err := io.Copy(file, io.LimitReader(chartContextReader{ctx, body}, limit+1))
	var limitErr *http.MaxBytesError
	if n > limit || errors.As(err, &limitErr) {
		return domain.Asset{}, chartSizeError("Helm chart archive exceeds the compressed size limit")
	}
	if ctx.Err() != nil {
		return domain.Asset{}, ctx.Err()
	}
	if err != nil {
		var writeErr *os.PathError
		if errors.As(err, &writeErr) && writeErr.Path == file.Name() {
			return domain.Asset{}, domain.StorageError("write Helm chart staging file", err)
		}
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("read Helm chart archive: %v", err))
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, domain.StorageError("rewind Helm chart staging file", err)
	}
	meta, err := extractChartMeta(chartContextReader{ctx, file}, maxChartUnpackedBytes, true)
	if ctx.Err() != nil {
		return domain.Asset{}, ctx.Err()
	}
	if err != nil {
		return domain.Asset{}, err
	}
	if !isValidChartName(meta.Name) {
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("invalid chart name %q in Chart.yaml", meta.Name))
	}
	if !isValidVersion(meta.Version) {
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("invalid chart version %q in Chart.yaml", meta.Version))
	}
	if contentType == "" {
		contentType = "application/gzip"
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, domain.StorageError("rewind Helm chart staging file", err)
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        chartPath(meta.Name, meta.Version),
		ContentType:    contentType,
		Body:           chartContextReader{ctx, file},
		Coordinate:     buildCoord(meta),
		ExpectedSHA256: expectedSHA256,
	})
}

type chartContextReader struct {
	ctx  context.Context
	body io.Reader
}

func (r chartContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.body.Read(p)
}

// ExtractChartMeta validates the gzipped tar stream and extracts its root Chart.yaml metadata.
func ExtractChartMeta(tgzBytes []byte) (ChartMeta, error) {
	return extractChartMeta(bytes.NewReader(tgzBytes), maxChartUnpackedBytes, true)
}

func extractChartMeta(src io.Reader, unpackedLimit int64, verifyArchive bool) (ChartMeta, error) {
	gzr, err := gzip.NewReader(src)
	if err != nil {
		return ChartMeta{}, domain.InvalidInput(fmt.Sprintf("open Helm gzip stream: %v", err))
	}
	defer gzr.Close()

	stream := &io.LimitedReader{R: gzr, N: unpackedLimit + 1}
	meta, err := readChartTar(stream, verifyArchive)
	if stream.N == 0 {
		return ChartMeta{}, chartSizeError("Helm chart archive exceeds the unpacked size limit")
	}
	if err != nil {
		return ChartMeta{}, domain.InvalidInput(fmt.Sprintf("invalid Helm chart archive: %v", err))
	}
	return meta, nil
}

// tar.Reader accepts EOF in place of the two closing zero blocks. Require
// both blocks so a truncated tar cannot pass even inside a valid gzip stream.
type chartTarStream struct{ io.Reader }

func (s chartTarStream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func readChartTar(stream io.Reader, verifyArchive bool) (ChartMeta, error) {
	tr := tar.NewReader(chartTarStream{stream})
	var chartYAML []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ChartMeta{}, fmt.Errorf("read tar header: %w", err)
		}
		if chartYAML != nil || (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA) {
			continue
		}
		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		parts := strings.Split(cleaned, "/")
		// Accept Chart.yaml at the root or within the chart directory.
		if len(parts) > 2 || parts[len(parts)-1] != "Chart.yaml" {
			continue
		}
		if hdr.Size > maxChartYAMLBytes {
			return ChartMeta{}, fmt.Errorf("Chart.yaml exceeds the size limit")
		}
		chartYAML, err = io.ReadAll(tr)
		if err != nil {
			return ChartMeta{}, fmt.Errorf("read Chart.yaml: %w", err)
		}
		if !verifyArchive {
			break
		}
	}

	if verifyArchive {
		if err := finishChartGzip(stream); err != nil {
			return ChartMeta{}, err
		}
	}

	if chartYAML == nil {
		return ChartMeta{}, fmt.Errorf("Chart.yaml not found in chart archive")
	}
	meta := parseChartYAML(string(chartYAML))
	if meta.Name == "" || meta.Version == "" {
		return ChartMeta{}, fmt.Errorf("Chart.yaml missing required name or version")
	}
	return meta, nil
}

// tar.Reader stops at the tar terminator. Read through the gzip trailer
// to verify its CRC and length, accepting only tar record padding.
func finishChartGzip(stream io.Reader) error {
	var buf, zeros [32 << 10]byte
	for {
		n, err := stream.Read(buf[:])
		if !bytes.Equal(buf[:n], zeros[:n]) {
			return fmt.Errorf("unexpected data after tar terminator")
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("finish gzip stream: %w", err)
		}
	}
}
