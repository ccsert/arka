package s3

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestURLAddressing(t *testing.T) {
	pathStore, err := New(Config{
		Endpoint:  "http://127.0.0.1:9000",
		Bucket:    "arka-blobs",
		AccessKey: "ak",
		SecretKey: "sk",
		PathStyle: true,
	})
	if err != nil {
		t.Fatalf("New path-style: %v", err)
	}
	if got := pathStore.bucketURL().String(); got != "http://127.0.0.1:9000/arka-blobs" {
		t.Fatalf("unexpected path-style bucket URL: %s", got)
	}
	if got := pathStore.objectURL("blobs/ab/cd/abcd").String(); got != "http://127.0.0.1:9000/arka-blobs/blobs/ab/cd/abcd" {
		t.Fatalf("unexpected path-style object URL: %s", got)
	}

	vhostStore, err := New(Config{
		Endpoint:  "https://s3.us-east-1.amazonaws.com",
		Bucket:    "arka-prod",
		AccessKey: "ak",
		SecretKey: "sk",
		PathStyle: false,
	})
	if err != nil {
		t.Fatalf("New vhost-style: %v", err)
	}
	if got := vhostStore.bucketURL().String(); got != "https://arka-prod.s3.us-east-1.amazonaws.com/" {
		t.Fatalf("unexpected vhost bucket URL: %s", got)
	}
	if got := vhostStore.objectURL("blobs/ab/cd/abcd").String(); got != "https://arka-prod.s3.us-east-1.amazonaws.com/blobs/ab/cd/abcd" {
		t.Fatalf("unexpected vhost object URL: %s", got)
	}
}

func TestCanonicalQuerySorting(t *testing.T) {
	if got := canonicalQueryString("uploads="); got != "uploads=" {
		t.Fatalf("unexpected uploads canonical query: %q", got)
	}
	if got := canonicalQueryString("uploadId=abc+123&partNumber=2"); got != "partNumber=2&uploadId=abc%20123" {
		t.Fatalf("unexpected sorted query: %q", got)
	}
}

func TestStoreLifecycleWithMockS3(t *testing.T) {
	var (
		mu             sync.Mutex
		bucketCreated  bool
		objects        = make(map[string][]byte)
		putCount       int
		multipartParts = make(map[string]map[int][]byte)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		// Bucket operations: /test-bucket
		if r.URL.Path == "/test-bucket" {
			switch r.Method {
			case http.MethodHead:
				if !bucketCreated {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusOK)
			case http.MethodPut:
				bucketCreated = true
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return
		}

		key := strings.TrimPrefix(r.URL.Path, "/test-bucket/")
		q := r.URL.Query()

		// Multipart initiate
		if r.Method == http.MethodPost && q.Has("uploads") {
			uploadID := "upload-1"
			multipartParts[uploadID] = make(map[int][]byte)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>`))
			return
		}

		// Multipart upload part
		if r.Method == http.MethodPut && q.Get("uploadId") != "" && q.Get("partNumber") != "" {
			partNum, _ := strconv.Atoi(q.Get("partNumber"))
			data, _ := io.ReadAll(r.Body)
			multipartParts[q.Get("uploadId")][partNum] = data
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, partNum))
			w.WriteHeader(http.StatusOK)
			return
		}

		// Multipart complete
		if r.Method == http.MethodPost && q.Get("uploadId") != "" {
			var req completeMultipartRequest
			if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var combined bytes.Buffer
			parts := multipartParts[q.Get("uploadId")]
			for _, p := range req.Parts {
				combined.Write(parts[p.PartNumber])
			}
			objects[key] = combined.Bytes()
			putCount++
			w.WriteHeader(http.StatusOK)
			return
		}

		switch r.Method {
		case http.MethodHead:
			if _, ok := objects[key]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			objects[key] = data
			putCount++
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	autoCreate := true
	rawCfg, _ := json.Marshal(Config{
		Endpoint:           srv.URL,
		Region:             "us-east-1",
		Bucket:             "test-bucket",
		AccessKey:          "test-ak",
		SecretKey:          "test-sk",
		PathStyle:          true,
		AutoCreateBucket:   &autoCreate,
		MultipartThreshold: 64,
		PartSize:           20,
	})

	ctx := context.Background()
	bs, err := Factory(ctx, rawCfg)
	if err != nil {
		t.Fatalf("Factory: %v", err)
	}
	store := bs.(*Store)

	if err := store.Health(ctx); err != nil {
		t.Fatalf("Health: %v", err)
	}

	// Small object PUT + dedup
	small := []byte("hello rustfs")
	d1, err := store.Put(ctx, bytes.NewReader(small))
	if err != nil {
		t.Fatalf("Put small: %v", err)
	}
	d2, err := store.Put(ctx, bytes.NewReader(small))
	if err != nil {
		t.Fatalf("Put small dedup: %v", err)
	}
	if d1.SHA256 != d2.SHA256 {
		t.Fatalf("digest mismatch: %s vs %s", d1.SHA256, d2.SHA256)
	}
	mu.Lock()
	if putCount != 1 {
		t.Fatalf("expected dedup to avoid second upload, putCount=%d", putCount)
	}
	mu.Unlock()

	// Multipart upload (>64 bytes threshold, 20 byte parts = 5 parts)
	big := bytes.Repeat([]byte("0123456789abcdef"), 6) // 96 bytes
	bigDigest, err := store.Put(ctx, bytes.NewReader(big))
	if err != nil {
		t.Fatalf("Put multipart: %v", err)
	}
	rc, err := store.Open(ctx, bigDigest.SHA256)
	if err != nil {
		t.Fatalf("Open multipart: %v", err)
	}
	gotBig, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(gotBig, big) {
		t.Fatalf("multipart payload mismatch: err=%v len=%d", err, len(gotBig))
	}

	// Presigned URL sanity check
	presigned, err := store.PresignGet(ctx, bigDigest.SHA256, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	for _, want := range []string{"X-Amz-Algorithm=AWS4-HMAC-SHA256", "X-Amz-Expires=300", "X-Amz-Signature="} {
		if !strings.Contains(presigned, want) {
			t.Fatalf("presigned URL missing %q: %s", want, presigned)
		}
	}

	// Delete & verify gone
	if err := store.Delete(ctx, bigDigest.SHA256); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	exists, err := store.Exists(ctx, bigDigest.SHA256)
	if err != nil || exists {
		t.Fatalf("expected object deleted, exists=%v err=%v", exists, err)
	}
}

// TestLiveRustFSIntegration verifies end-to-end compatibility against a real RustFS/S3 server.
// Run via: make test-s3
func TestLiveRustFSIntegration(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("ARKA_TEST_S3_ENDPOINT"))
	if endpoint == "" {
		t.Skip("set ARKA_TEST_S3_ENDPOINT to run live RustFS integration tests")
	}
	accessKey := os.Getenv("ARKA_TEST_S3_ACCESS_KEY")
	secretKey := os.Getenv("ARKA_TEST_S3_SECRET_KEY")
	if accessKey == "" {
		accessKey = "arka-rustfs"
	}
	if secretKey == "" {
		secretKey = "arka-rustfs-dev-password"
	}

	bucket := fmt.Sprintf("arka-it-%d", time.Now().UnixNano())
	autoCreate := true
	rawCfg, err := json.Marshal(Config{
		Endpoint:           endpoint,
		Region:             "us-east-1",
		Bucket:             bucket,
		AccessKey:          accessKey,
		SecretKey:          secretKey,
		PathStyle:          true,
		AutoCreateBucket:   &autoCreate,
		MultipartThreshold: 6 << 20, // 6 MiB threshold for live multipart test
		PartSize:           5 << 20, // 5 MiB S3 minimum part size
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}

	ctx := context.Background()
	bs, err := Factory(ctx, rawCfg)
	if err != nil {
		t.Fatalf("Factory against RustFS %s: %v", endpoint, err)
	}
	store := bs.(*Store)
	defer func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, store.bucketURL().String(), nil)
		if err == nil {
			store.signV4(req, emptySHA256)
			if resp, err := store.client.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
	}()

	if err := store.Health(ctx); err != nil {
		t.Fatalf("RustFS Health: %v", err)
	}

	empty, err := store.Put(ctx, strings.NewReader(""))
	if err != nil || empty.SizeBytes != 0 || empty.SHA256 != emptySHA256 {
		t.Fatalf("put empty object: %+v (%v)", empty, err)
	}
	defer func() {
		if err := store.Delete(ctx, empty.SHA256); err != nil {
			t.Error(err)
		}
	}()
	emptyObject, err := store.Open(ctx, empty.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	emptyBytes, err := io.ReadAll(emptyObject)
	_ = emptyObject.Close()
	if err != nil || len(emptyBytes) != 0 {
		t.Fatalf("open empty object: %q (%v)", emptyBytes, err)
	}

	// 1. Small object Put / Exists / Open / PresignGet / Delete
	smallPayload := []byte("Arka live RustFS verification payload")
	smallDigest, err := store.Put(ctx, bytes.NewReader(smallPayload))
	if err != nil {
		t.Fatalf("Put small to RustFS: %v", err)
	}
	defer func() { _ = store.Delete(ctx, smallDigest.SHA256) }()

	ok, err := store.Exists(ctx, smallDigest.SHA256)
	if err != nil || !ok {
		t.Fatalf("Exists small: ok=%v err=%v", ok, err)
	}

	rc, err := store.Open(ctx, smallDigest.SHA256)
	if err != nil {
		t.Fatalf("Open small: %v", err)
	}
	gotSmall, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(gotSmall, smallPayload) {
		t.Fatalf("Open small content mismatch: err=%v got=%q", err, string(gotSmall))
	}

	rangeReader, err := store.OpenRange(ctx, smallDigest.SHA256, 3, 8)
	if err != nil {
		t.Fatalf("OpenRange against RustFS: %v", err)
	}
	rangeBytes, err := io.ReadAll(rangeReader)
	_ = rangeReader.Close()
	if err != nil || !bytes.Equal(rangeBytes, smallPayload[3:9]) {
		t.Fatalf("RustFS range content = %q, err = %v", rangeBytes, err)
	}

	// Verify SigV4 Presigned URL works directly against RustFS without auth headers!
	presignedURL, err := store.PresignGet(ctx, smallDigest.SHA256, 2*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	resp, err := http.Get(presignedURL) //nolint:gosec
	if err != nil {
		t.Fatalf("GET presigned URL: %v", err)
	}
	presignedBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(presignedBody, smallPayload) {
		t.Fatalf("presigned GET failed: status=%d body=%q", resp.StatusCode, string(presignedBody))
	}

	// 2. Real Multipart Upload (6.5 MiB -> 2 parts of 5 MiB + 1.5 MiB) on RustFS
	bigPayload := make([]byte, (6<<20)+(512<<10))
	if _, err := rand.Read(bigPayload); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	expectedSum := sha256.Sum256(bigPayload)
	expectedHex := hex.EncodeToString(expectedSum[:])

	bigDigest, err := store.Put(ctx, bytes.NewReader(bigPayload))
	if err != nil {
		t.Fatalf("Multipart Put to RustFS: %v", err)
	}
	defer func() { _ = store.Delete(ctx, bigDigest.SHA256) }()

	if bigDigest.SHA256 != expectedHex || bigDigest.SizeBytes != int64(len(bigPayload)) {
		t.Fatalf("multipart digest mismatch: got %+v want sha256=%s size=%d", bigDigest, expectedHex, len(bigPayload))
	}

	bigRC, err := store.Open(ctx, bigDigest.SHA256)
	if err != nil {
		t.Fatalf("Open multipart from RustFS: %v", err)
	}
	h := sha256.New()
	n, err := io.Copy(h, bigRC)
	_ = bigRC.Close()
	if err != nil || n != int64(len(bigPayload)) || hex.EncodeToString(h.Sum(nil)) != expectedHex {
		t.Fatalf("multipart readback mismatch: err=%v n=%d sha=%s", err, n, hex.EncodeToString(h.Sum(nil)))
	}

	if err := store.Delete(ctx, bigDigest.SHA256); err != nil {
		t.Fatalf("Delete multipart: %v", err)
	}
	stillThere, err := store.Exists(ctx, bigDigest.SHA256)
	if err != nil || stillThere {
		t.Fatalf("expected deleted multipart gone, exists=%v err=%v", stillThere, err)
	}
}

func TestOpenRange(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, status := range []int{http.StatusPartialContent, http.StatusOK, http.StatusNotFound, http.StatusRequestedRangeNotSatisfiable} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/blobs/blobs/aa/aa/"+digest || r.Header.Get("Range") != "bytes=2-4" ||
					!strings.Contains(r.Header.Get("Authorization"), "SignedHeaders=") {
					t.Errorf("unexpected storage request: %s %s headers %v", r.Method, r.URL.Path, r.Header)
				}
				if status == http.StatusPartialContent {
					w.Header().Set("Content-Range", "bytes 2-4/6")
				}
				w.WriteHeader(status)
				switch status {
				case http.StatusPartialContent:
					_, _ = io.WriteString(w, "cde")
				case http.StatusOK:
					_, _ = io.WriteString(w, "abcdef")
				}
			}))
			defer server.Close()
			store, err := New(Config{Endpoint: server.URL, Bucket: "blobs", AccessKey: "ak", SecretKey: "sk", PathStyle: true})
			if err != nil {
				t.Fatal(err)
			}
			rc, err := store.OpenRange(context.Background(), digest, 2, 4)
			if status >= 400 {
				if err == nil || (status == http.StatusNotFound && !os.IsNotExist(err)) {
					t.Fatalf("OpenRange error = %v for upstream %d", err, status)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			got, err := io.ReadAll(rc)
			if string(got) != "cde" || err != nil {
				t.Fatalf("range = %q, err = %v", got, err)
			}
		})
	}
}

func TestPresignGetUsesPublicEndpoint(t *testing.T) {
	cfg := Config{
		Endpoint: "http://rustfs.internal:9000", PublicEndpoint: "https://downloads.example.test:8443/storage/",
		Bucket: "repo", AccessKey: "test-key", SecretKey: "test-secret", PathStyle: true,
	}
	store, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	link, err := store.PresignGet(context.Background(), digest, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	presigned, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := presigned.Query()
	if presigned.Scheme != "https" || presigned.Host != "downloads.example.test:8443" ||
		presigned.Path != "/storage/repo/blobs/aa/aa/"+digest ||
		q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || q.Get("X-Amz-Expires") != "120" ||
		q.Get("X-Amz-SignedHeaders") != "host" || !strings.HasPrefix(q.Get("X-Amz-Credential"), "test-key/") {
		t.Fatalf("unexpected presigned URL: %s", presigned)
	}
	ts, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		t.Fatal(err)
	}
	publicTarget := &url.URL{Scheme: "https", Host: "downloads.example.test:8443", Path: "/storage/repo/blobs/aa/aa/" + digest}
	creds, err := store.credentials.snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := store.presignV4At(http.MethodGet, publicTarget, 2*time.Minute, ts, creds); link != want {
		t.Fatal("signature must use the complete public URL")
	}
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	signed, err := url.Parse(store.presignV4At(http.MethodGet, publicTarget, 2*time.Minute, fixed, creds))
	if err != nil {
		t.Fatal(err)
	}
	// Fixed SigV4 vector for the public host, port, and path prefix.
	if got := signed.Query().Get("X-Amz-Signature"); got != "cbe194b95056180e40cfda76a619c83cd8593101683e7bf1d44db192944d303f" {
		t.Fatalf("public endpoint signature = %s", got)
	}
	if got := store.objectURL(blobKey(digest)).Host; got != "rustfs.internal:9000" {
		t.Fatalf("internal storage host = %s", got)
	}
}
