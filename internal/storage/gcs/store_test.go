package gcs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/testutil/gcstest"
)

const testBucket = "gcs-test_bucket"

func emulator(t *testing.T) (*Store, *gcstest.Server) {
	t.Helper()
	handler := gcstest.New()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	bs, err := New(Config{Bucket: testBucket, Prefix: "reg/objects/", Endpoint: server.URL, AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	return bs.(*Store), handler
}

func assertBody(t *testing.T, body io.ReadCloser, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != want {
		t.Fatalf("read %q, err %v, want %q", got, err, want)
	}
}

func TestBlobLifecycle(t *testing.T) {
	s, backend := emulator(t)
	ctx := t.Context()
	const payload = "hello, Cloud Storage!"
	dig, err := s.Put(ctx, strings.NewReader(payload))
	if err != nil || dig.SizeBytes != int64(len(payload)) || dig.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(payload))) ||
		len(dig.SHA512) != 128 || len(dig.SHA1) != 40 || len(dig.MD5) != 32 {
		t.Fatalf("unexpected put result %+v: %v", dig, err)
	}
	dup, err := s.Put(ctx, strings.NewReader(payload))
	if err != nil || dup != dig {
		t.Fatalf("duplicate put %+v: %v", dup, err)
	}
	body, err := s.Open(ctx, dig.SHA256)
	assertBody(t, body, err, payload)
	body, err = s.OpenRange(ctx, dig.SHA256, 2, 8)
	assertBody(t, body, err, payload[2:9])
	exists, err := s.Exists(ctx, dig.SHA256)
	if err != nil || !exists {
		t.Fatalf("stat blob: %v, %v", exists, err)
	}
	if err := s.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if names := backend.Names(testBucket); len(names) != 1 {
		t.Fatalf("unexpected objects after health probe: %v", names)
	}
	if err := s.Delete(spi.WithBlobDeletionIdentity(ctx, "wrong-location"), dig.SHA256); !domain.IsCode(err, domain.ErrCodeInvalidState) {
		t.Fatalf("mismatched GC claim: %v", err)
	}
	for range 2 {
		if err := s.Delete(ctx, dig.SHA256); err != nil {
			t.Fatal(err)
		}
	}
	exists, err = s.Exists(ctx, dig.SHA256)
	if err != nil || exists {
		t.Fatalf("stat deleted blob: %v, %v", exists, err)
	}
	_, err = s.Open(ctx, dig.SHA256)
	if !hasStatus(err, http.StatusNotFound) {
		t.Fatalf("open missing blob: %v", err)
	}
}

func TestRangeRejectsFullBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-2" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("missing range or encoding header")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	s, err := New(Config{Bucket: testBucket, Endpoint: server.URL, AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.(spi.RangeBlobStore).OpenRange(t.Context(), strings.Repeat("a", 64), 0, 2); !hasStatus(err, http.StatusOK) {
		t.Fatalf("range accepted a full response: %v", err)
	}
}

func TestSharedStagingAndVerifiedCommit(t *testing.T) {
	s, backend := emulator(t)
	peer, err := New(Config{Bucket: testBucket, Prefix: s.prefix, Endpoint: s.endpoint.String(), AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	staging := peer.(spi.StagingStore)
	ctx := t.Context()
	id, other := domain.NewUploadID(), domain.NewUploadID()
	var parts []domain.UploadID
	var payload bytes.Buffer
	for i := range 5 {
		part := domain.NewUploadID()
		data := bytes.Repeat([]byte{byte('a' + i)}, 1<<20)
		if err := s.WritePart(ctx, id, part, data); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part)
		payload.Write(data)
	}
	if err := s.WritePart(ctx, other, domain.NewUploadID(), []byte("another session")); err != nil {
		t.Fatal(err)
	}
	commit := func(expected string) error {
		var readers []io.Reader
		for _, part := range parts {
			body, err := staging.OpenPart(ctx, id, part)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			readers = append(readers, body)
		}
		_, err := peer.Put(ctx, spi.VerifiedUploadBody(io.MultiReader(readers...), expected))
		return err
	}
	if err := commit(strings.Repeat("0", 64)); !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatalf("wrong commit digest: %v", err)
	}
	if len(backend.Names(testBucket)) != 6 {
		t.Fatal("mismatched commit published an object")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload.Bytes()))
	if err := commit(digest); err != nil {
		t.Fatal(err)
	}
	if err := staging.ClearParts(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, name := range backend.Names(testBucket) {
		if strings.HasPrefix(name, s.stagingPrefix(id)) {
			t.Fatalf("paginated cleanup missed %s", name)
		}
	}
	body, err := s.Open(ctx, digest)
	assertBody(t, body, err, payload.String())
	if len(backend.Names(testBucket)) != 2 {
		t.Fatal("cleanup affected another session or the committed object")
	}
}

func TestGenerationInventory(t *testing.T) {
	s, backend := emulator(t)
	now := time.Now()
	older := now.Add(-time.Hour)
	want := []string{strings.Repeat("a", 96), strings.Repeat("b", 96), strings.Repeat("c", 96)}
	for _, key := range want {
		name, _ := s.name(key)
		backend.Seed(testBucket, name, []byte("old"), older)
	}
	recent, _ := s.name(strings.Repeat("d", 96))
	legacy, _ := s.name(strings.Repeat("e", 64))
	backend.Seed(testBucket, recent, nil, now)
	backend.Seed(testBucket, legacy, nil, older)
	backend.Seed(testBucket, s.withPrefix("blobs/aa/ef/")+want[0], nil, older)
	var got []string
	if err := s.WalkGenerationObjects(t.Context(), now, func(obj spi.GenerationObject) error {
		if obj.SizeBytes != 3 {
			t.Errorf("wrong object size: %+v", obj)
		}
		got = append(got, obj.Key)
		return nil
	}); err != nil || !slices.Equal(got, want) {
		t.Fatalf("generation inventory %v: %v", got, err)
	}
}

func TestListingCycle(t *testing.T) {
	seen := map[string]string{"": "a", "a": "b", "b": "a"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(struct {
			Next string `json:"nextPageToken"`
		}{seen[r.URL.Query().Get("pageToken")]})
	}))
	defer server.Close()
	s, err := New(Config{Bucket: testBucket, Endpoint: server.URL, AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.(spi.GenerationObjectInventory).WalkGenerationObjects(t.Context(), time.Now(), func(spi.GenerationObject) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "repeated a page token") {
		t.Fatalf("cycle was accepted: %v", err)
	}
}

func TestAnonymousNeverFollowsRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected redirect request")
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	s, err := New(Config{Bucket: testBucket, Endpoint: redirect.URL, AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(context.Background(), strings.Repeat("a", 64)); !hasStatus(err, http.StatusTemporaryRedirect) {
		t.Fatalf("unexpected redirect result: %v", err)
	}
}

func TestCleanupRequiresConfirmedGCSNotFound(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		found bool
	}{
		{"proxy HTML", "<html>not found</html>", false},
		{"other JSON error", `{"error":{"code":404,"errors":[{"reason":"forbidden"}]}}`, false},
		{"oversized JSON", strings.Repeat(" ", 17<<10) + `{"error":{"code":404,"errors":[{"reason":"notFound"}]}}`, false},
		{"deleted bucket", `{"error":{"code":404,"errors":[{"reason":"notFound"}]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			store, err := New(Config{Bucket: testBucket, Endpoint: server.URL, AuthMode: "anonymous"})
			if err != nil {
				t.Fatal(err)
			}
			key := strings.Repeat("a", 64)
			ctx := t.Context()
			if err := store.Delete(ctx, key); (err == nil) != tc.found {
				t.Errorf("object delete: %v", err)
			}
			if err := store.(spi.StagingStore).ClearParts(ctx, domain.NewUploadID()); (err == nil) != tc.found {
				t.Errorf("session cleanup: %v", err)
			}
			if exists, err := store.Exists(ctx, key); exists || (err == nil) != tc.found {
				t.Errorf("object stat: exists=%v, err=%v", exists, err)
			}
			if err := store.(spi.GenerationObjectInventory).WalkGenerationObjects(ctx, time.Now(),
				func(spi.GenerationObject) error { return nil }); !hasStatus(err, http.StatusNotFound) {
				t.Errorf("generation inventory must report a missing bucket: %v", err)
			}
		})
	}
}
