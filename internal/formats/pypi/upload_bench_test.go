package pypi

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type discardUpload struct{ *mockRuntime }

func (discardUpload) PutAsset(_ context.Context, q spi.PutAssetRequest) (domain.Asset, error) {
	_, err := io.Copy(io.Discard, q.Body)
	return domain.Asset{}, err
}

func BenchmarkUpload32MiB(b *testing.B) {
	const size = 32 << 20
	var payload bytes.Buffer
	m := multipart.NewWriter(&payload)
	f, _ := m.CreateFormFile("content", "demo-1.whl")
	f.Write(make([]byte, size))
	m.WriteField("name", "demo")
	m.WriteField("version", "1")
	m.Close()
	d, rt := New(), discardUpload{newMockRuntime()}
	req := spi.ProtocolRequest{Repository: domain.Repository{ID: domain.NewRepoID(), Name: "bench", Type: domain.RepoTypeHosted}}
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		r := httptest.NewRequest("POST", "/", bytes.NewReader(payload.Bytes()))
		r.Header.Set("Content-Type", m.FormDataContentType())
		w := httptest.NewRecorder()
		d.Serve(w, r, req, rt)
		if r.MultipartForm != nil {
			r.MultipartForm.RemoveAll()
		}
		if w.Code != 200 {
			b.Fatal(w.Code, w.Body.String())
		}
	}
}
