package s3

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestStagingUsesSTSSessionCredentials(t *testing.T) {
	exchanges := mockWebIdentitySTS(t)
	id, part := domain.NewUploadID(), domain.NewUploadID()
	prefix := "staging/" + id.String() + "/"
	key := prefix + part.String()
	var mu sync.Mutex
	var stored []byte
	var calls []string
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkSessionSignature(t, r)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/bucket" && r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" && r.URL.Query().Get("prefix") == prefix {
			calls = append(calls, "LIST")
			fmt.Fprint(w, "<ListBucketResult>")
			if stored != nil {
				fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", key)
			}
			fmt.Fprint(w, "</ListBucketResult>")
			return
		}
		if r.URL.Path != "/bucket/"+key {
			t.Errorf("unexpected staging path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		calls = append(calls, r.Method)
		switch r.Method {
		case http.MethodPut:
			var err error
			stored, err = io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
		case http.MethodGet:
			_, _ = w.Write(stored)
		case http.MethodDelete:
			stored = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer endpoint.Close()
	s, err := New(Config{Endpoint: endpoint.URL, Bucket: "bucket", Region: "us-east-1", PathStyle: true, AuthMode: "aws_default"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.WritePart(t.Context(), id, part, []byte("signed staging payload")); err != nil {
		t.Fatal(err)
	}
	body, err := s.OpenPart(t.Context(), id, part)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(data) != "signed staging payload" {
		t.Fatal("staged content read-back failed", err)
	}
	if err = s.ClearParts(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"PUT", "GET", "LIST", "DELETE", "LIST"}) || exchanges.Load() != 2 {
		t.Fatalf("staging calls %v, STS exchanges %d", calls, exchanges.Load())
	}
}
