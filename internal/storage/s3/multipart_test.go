package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

type multipartProbe struct {
	active, peak, parts, aborts, completes atomic.Int32
	fail                                   atomic.Int32
	overlap                                chan struct{}
}

func (p *multipartProbe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodHead:
		w.WriteHeader(404)
	case q.Has("uploads"):
		fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>test</UploadId></InitiateMultipartUploadResult>")
	case r.Method == http.MethodDelete:
		p.aborts.Add(1)
	case r.Method == http.MethodPost:
		var req completeMultipartRequest
		if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for i, v := range req.Parts {
			if v.PartNumber != i+1 || v.ETag != strconv.Itoa(i+1) {
				http.Error(w, "unordered or incorrect ETag", 400)
				return
			}
		}
		p.completes.Add(1)
	case r.Method == http.MethodPut:
		if q.Has("partNumber") {
			p.parts.Add(1)
			n := p.active.Add(1)
			defer p.active.Add(-1)
			for old := p.peak.Load(); n > old && !p.peak.CompareAndSwap(old, n); old = p.peak.Load() {
			}
			if p.overlap != nil {
				if n == 2 {
					select {
					case <-p.overlap:
					default:
						close(p.overlap)
					}
				}
				select {
				case <-p.overlap:
				case <-time.After(5 * time.Second):
					http.Error(w, "no overlap", 500)
					return
				}
			}
			if q.Get("partNumber") == "2" && (p.fail.Load() < 0 || p.fail.CompareAndSwap(1, 0)) {
				http.Error(w, "injected", 500)
				return
			}
			w.Header().Set("ETag", q.Get("partNumber"))
		}
		h := sha256.New()
		if n, err := io.Copy(h, r.Body); err != nil || n != r.ContentLength || fmt.Sprintf("%x", h.Sum(nil)) != r.Header.Get("X-Amz-Content-Sha256") {
			http.Error(w, "payload checksum or length", 400)
		}
	}
}

func TestMultipartBoundaries(t *testing.T) {
	for _, size := range []int{1024, (32 << 20) - 1, 32 << 20, (32 << 20) + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			probe := new(multipartProbe)
			if size >= 32<<20 {
				probe.overlap = make(chan struct{})
			}
			srv := httptest.NewServer(probe)
			defer srv.Close()
			s, err := New(Config{Endpoint: srv.URL, Bucket: "test", AccessKey: "ak", SecretKey: "sk", PathStyle: true, MultipartConcurrency: 2})
			if err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte("abcd"), (size+3)/4)[:size]
			digest, err := s.Put(t.Context(), bytes.NewReader(payload))
			if err != nil || digest.SHA256 != fmt.Sprintf("%x", sha256.Sum256(payload)) {
				t.Fatalf("put: %+v, %v", digest, err)
			}
			if size >= 32<<20 {
				if probe.peak.Load() != 2 || int(probe.parts.Load()) != (size+(16<<20)-1)/(16<<20) || probe.completes.Load() != 1 {
					t.Fatalf("peak %d, parts %d, completes %d", probe.peak.Load(), probe.parts.Load(), probe.completes.Load())
				}
			} else if probe.parts.Load() != 0 {
				t.Fatal("unexpected multipart")
			}
		})
	}
}

func TestFailedPartAbortsAndCanRetry(t *testing.T) {
	p := new(multipartProbe)
	p.fail.Store(-1)
	srv := httptest.NewServer(p)
	defer srv.Close()
	s, _ := New(Config{Endpoint: srv.URL, Bucket: "test", AccessKey: "ak", SecretKey: "sk", PathStyle: true, MultipartThreshold: 8, PartSize: 4})
	if _, err := s.Put(t.Context(), bytes.NewReader([]byte("123456789"))); err == nil || p.aborts.Load() != 1 || p.completes.Load() != 0 {
		t.Fatalf("abort: %v", err)
	}
	p.fail.Store(1)
	before := p.parts.Load()
	if _, err := s.Put(t.Context(), bytes.NewReader([]byte("123456789"))); err != nil || p.completes.Load() != 1 || p.parts.Load()-before != 4 {
		t.Fatalf("retry: %v", err)
	}
}

func BenchmarkMultipartPut(b *testing.B) {
	for _, size := range []int{1024, 32 << 20} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			srv := httptest.NewServer(new(multipartProbe))
			defer srv.Close()
			s, _ := New(Config{Endpoint: srv.URL, Bucket: "test", AccessKey: "ak", SecretKey: "sk", PathStyle: true})
			data := make([]byte, size)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := s.Put(context.Background(), bytes.NewReader(data)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestMultipartAbortAfterCancellationAndValidationErrors(t *testing.T) {
	for _, failure := range []string{"cancel", "etag", "checksum", "complete"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var aborts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "HEAD":
					w.WriteHeader(404)
				case r.URL.Query().Has("uploads"):
					io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>test</UploadId></InitiateMultipartUploadResult>")
				case r.Method == "DELETE":
					aborts.Add(1)
				case r.Method == "PUT":
					io.Copy(io.Discard, r.Body)
					if failure == "cancel" {
						cancel()
						return
					}
					if failure != "etag" {
						w.Header().Set("ETag", "tag")
					}
					if failure == "checksum" {
						w.Header().Set("X-Amz-Checksum-Sha256", "wrong")
					}
				case r.Method == "POST":
					io.WriteString(w, "<Error><Code>InvalidPart</Code></Error>")
				}
			}))
			defer srv.Close()
			s, err := New(Config{Endpoint: srv.URL, Bucket: "test", PathStyle: true, AccessKey: "ak", SecretKey: "sk", MultipartThreshold: 1, PartSize: 1})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Put(ctx, bytes.NewReader([]byte{1, 2})); err == nil || aborts.Load() != 1 {
				t.Fatal(err, aborts.Load())
			}
		})
	}
}

func TestMultipartAbortTimesOutAfterCanceledUpload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceledAt := make(chan time.Time, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Query().Has("uploads"):
			io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>test</UploadId></InitiateMultipartUploadResult>")
		case r.Method == http.MethodPut:
			io.Copy(io.Discard, r.Body)
			canceledAt <- time.Now()
			cancel()
		case r.Method == http.MethodDelete && r.URL.Query().Get("uploadId") == "test":
			// Simulate a delayed S3 response that exceeds the cleanup budget.
			select {
			case <-r.Context().Done():
			case <-time.After(12 * time.Second):
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	s, err := New(Config{Endpoint: srv.URL, Bucket: "test", PathStyle: true, AccessKey: "ak", SecretKey: "sk", MultipartThreshold: 1, PartSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Put(ctx, bytes.NewReader([]byte{1}))
	if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected upload cancellation and an abort deadline, got %v", err)
	}
	if elapsed := time.Since(<-canceledAt); elapsed > 10*time.Second+750*time.Millisecond {
		t.Fatalf("abort took %v after upload cancellation, want at most 10.75s", elapsed)
	}
}
