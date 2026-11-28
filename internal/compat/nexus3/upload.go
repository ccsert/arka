package nexus3

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var coordinatePart = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]{0,254}$`)

func validPart(value string) bool { return coordinatePart.MatchString(value) }

type uploadFile struct {
	field  string
	header *multipart.FileHeader
	body   multipart.File
}

func (a *adapter) upload(w http.ResponseWriter, r *http.Request, _ string) error {
	name := r.URL.Query().Get("repository")
	if name == "" {
		return repositoryRequired()
	}
	repo, err := a.kernel.CatalogUploadRepository(r.Context(), name)
	if err != nil {
		return err
	}
	format := wireFormat(repo.Format)
	switch format {
	case "raw", "maven2", "npm", "pypi":
	default:
		return &domain.Error{Code: domain.ErrCodeUnsupportedFormat, Status: http.StatusNotImplemented, Message: "component upload is unsupported for this format"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.maxBody)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			return &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge, Message: "component upload exceeds the request limit"}
		}
		return domain.InvalidInput("invalid multipart component upload")
	}
	form := r.MultipartForm
	defer form.RemoveAll()
	files, err := uploadFiles(form, format)
	if err != nil {
		return err
	}
	defer func() {
		for _, file := range files {
			_ = file.body.Close()
		}
	}()
	for _, values := range form.Value {
		if len(values) != 1 {
			return domain.InvalidInput("multipart fields must be unique")
		}
	}

	switch format {
	case "npm", "pypi":
		file := files[0]
		req := file.request(r, form)
		req.RelPath = file.header.Filename
		err = a.kernel.UploadCatalogPackage(r.Context(), repo, req)
	case "raw":
		dir := strings.Trim(value(form, "raw.directory"), "/")
		if !auth.ValidResourcePath(dir) || strings.Contains(dir, "//") {
			return domain.InvalidInput("invalid Raw directory")
		}
		requests := make([]spi.PutAssetRequest, 0, len(files))
		for _, file := range files {
			req := file.request(r, form)
			filename := value(form, file.field+".filename")
			if !auth.ValidResourcePath(filename) || strings.TrimSpace(filename) == "" || strings.TrimSpace(filename) != filename || strings.Contains(filename, "/") {
				return domain.InvalidInput("invalid Raw asset filename")
			}
			req.RelPath = filename
			if dir != "" {
				req.RelPath = dir + "/" + filename
			}
			requests = append(requests, req)
		}
		err = a.kernel.UploadCatalogFiles(r.Context(), repo, requests)
	case "maven2":
		requests, buildErr := mavenRequests(r, form, files)
		if buildErr != nil {
			return buildErr
		}
		err = a.kernel.UploadCatalogFiles(r.Context(), repo, requests)
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func uploadFiles(form *multipart.Form, format string) ([]uploadFile, error) {
	n := len(form.File)
	if n < 1 || n > 32 {
		return nil, domain.InvalidInput("component upload requires between 1 and 32 assets")
	}
	if (format == "npm" || format == "pypi") && n != 1 {
		return nil, domain.InvalidInput("component upload requires exactly one package archive")
	}
	files := make([]uploadFile, 0, n)
	success := false
	defer func() {
		if !success {
			for _, f := range files {
				_ = f.body.Close()
			}
		}
	}()
	for i := 1; i <= n; i++ {
		field := format + ".asset"
		if format == "raw" || format == "maven2" {
			field += strconv.Itoa(i)
		}
		headers := form.File[field]
		if len(headers) != 1 {
			return nil, domain.InvalidInput("expected a single file in " + field)
		}
		body, err := headers[0].Open()
		if err != nil {
			return nil, domain.Internal("open uploaded asset", err)
		}
		files = append(files, uploadFile{field, headers[0], body})
	}
	success = true
	return files, nil
}

func (f uploadFile) request(r *http.Request, form *multipart.Form) spi.PutAssetRequest {
	req := spi.PutAssetRequest{
		Body: f.body, ContentType: f.header.Header.Get("Content-Type"),
		ExpectedSHA256: value(form, f.field+".sha256"), ExpectedSHA1: value(form, f.field+".sha1"), ExpectedMD5: value(form, f.field+".md5"),
	}
	if len(form.File) == 1 {
		if req.ExpectedSHA256 == "" {
			req.ExpectedSHA256 = r.Header.Get("X-Checksum-Sha256")
		}
		if req.ExpectedSHA1 == "" {
			req.ExpectedSHA1 = r.Header.Get("X-Checksum-Sha1")
		}
		if req.ExpectedMD5 == "" {
			req.ExpectedMD5 = r.Header.Get("X-Checksum-Md5")
		}
	}
	return req
}

func value(form *multipart.Form, key string) string {
	if v := form.Value[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func readPOM(file uploadFile) (mavenGAV, error) {
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(file.body, limit+1))
	if err != nil || len(b) > limit {
		return mavenGAV{}, domain.InvalidInput("invalid or oversized Maven POM")
	}
	if _, err := file.body.Seek(0, io.SeekStart); err != nil {
		return mavenGAV{}, domain.Internal("rewind Maven POM", err)
	}
	return decodeMavenPOM(b)
}

func repositoryRequired() error {
	return &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusUnprocessableEntity, Message: "repository is required"}
}
