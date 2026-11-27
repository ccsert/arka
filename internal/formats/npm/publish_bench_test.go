package npm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type discardPublish struct{ *mockRuntime }

func (discardPublish) PutAsset(_ context.Context, q spi.PutAssetRequest) (domain.Asset, error) {
	_, err := io.Copy(io.Discard, q.Body)
	return domain.Asset{}, err
}

func BenchmarkPublish32MiB(b *testing.B) {
	const size = 32 << 20
	var payload bytes.Buffer
	fmt.Fprint(&payload, `{"_attachments":{"demo-1.tgz":{"data":"`)
	enc := base64.NewEncoder(base64.StdEncoding, &payload)
	enc.Write(make([]byte, size))
	enc.Close()
	fmt.Fprint(&payload, `","length":33554432}},"versions":{"1":{"name":"demo"}}}`)
	d, rt := New(), discardPublish{newMockRuntime()}
	req := spi.ProtocolRequest{Repository: domain.Repository{ID: domain.NewRepoID(), Name: "bench", Type: domain.RepoTypeHosted}, RelPath: "demo"}
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		r := httptest.NewRequest("PUT", "/demo", bytes.NewReader(payload.Bytes()))
		w := httptest.NewRecorder()
		d.Serve(w, r, req, rt)
		if w.Code != 200 {
			b.Fatal(w.Code, w.Body.String())
		}
	}
}
