package azure

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	testPrefix = "instance/tenant"
	testKey    = "YXJrYS13NGItYXp1cml0ZS10ZXN0LWtleQ=="
)

func testConfig(endpoint string) Config {
	return Config{AccountName: "arkatest", Container: "artifacts", Endpoint: endpoint,
		Prefix: testPrefix, AuthMode: "shared_key", AccountKey: testKey}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type mockBlob struct {
	data     []byte
	modified time.Time
}

type mockAzure struct {
	mu          sync.Mutex
	objects     map[string]mockBlob
	requests    []string
	listResults []mockListResult
	now         time.Time
}

func (m *mockAzure) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, r.Method+" "+r.URL.RequestURI())
	const containerPath = "/arkatest/artifacts"
	if r.URL.Path == containerPath && r.URL.Query().Get("comp") == "list" {
		m.list(w, r)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, containerPath+"/")
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	object, exists := m.objects[name]
	switch r.Method {
	case http.MethodPut:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.objects[name] = mockBlob{data, m.now}
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		if !exists {
			w.Header().Set("x-ms-error-code", "BlobNotFound")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"test-etag"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(object.data)))
		w.Write(object.data)
	case http.MethodDelete:
		delete(m.objects, name)
		w.WriteHeader(http.StatusAccepted)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type mockListEntry struct {
	Name         string `xml:"Name"`
	LastModified string `xml:"Properties>Last-Modified"`
	Size         int    `xml:"Properties>Content-Length"`
}

type mockListResult struct {
	prefix, marker, next string
	entries              int
}

func (m *mockAzure) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	// Use index-based pagination to detect cleanup that reuses invalidated markers.
	offset, err := strconv.Atoi(query.Get("marker"))
	if query.Get("marker") == "" {
		offset, err = 0, nil
	}
	if err != nil || offset < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	names := make([]string, 0)
	for name := range m.objects {
		if strings.HasPrefix(name, query.Get("prefix")) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	page := struct {
		XMLName xml.Name        `xml:"EnumerationResults"`
		Items   []mockListEntry `xml:"Blobs>Blob"`
		Next    string          `xml:"NextMarker"`
	}{}
	for _, name := range names[min(offset, len(names)):min(offset+2, len(names))] {
		object := m.objects[name]
		page.Items = append(page.Items, mockListEntry{name, object.modified.Format(http.TimeFormat), len(object.data)})
	}
	if offset+2 < len(names) {
		page.Next = strconv.Itoa(offset + 2)
	}
	w.Header().Set("Content-Type", "application/xml")
	if err := xml.NewEncoder(w).Encode(page); err == nil {
		m.listResults = append(m.listResults, mockListResult{
			prefix: query.Get("prefix"), marker: query.Get("marker"), next: page.Next, entries: len(page.Items),
		})
	}
}

func TestAzureSharedStagingAndGenerationInventory(t *testing.T) {
	m := &mockAzure{objects: make(map[string]mockBlob), now: time.Now().UTC().Truncate(time.Second)}
	server := httptest.NewServer(m)
	defer server.Close()
	ctx := t.Context()
	a, err := New(testConfig(server.URL + "/arkatest"))
	requireNoError(t, err)
	b, err := New(testConfig(server.URL + "/arkatest"))
	requireNoError(t, err)
	stageA, stageB := a.(spi.StagingStore), b.(spi.StagingStore)
	id, neighbor := domain.NewUploadID(), domain.NewUploadID()
	first, second, third := domain.NewUploadID(), domain.NewUploadID(), domain.NewUploadID()
	requireNoError(t, stageA.WritePart(ctx, id, first, []byte("first")))
	requireNoError(t, stageB.WritePart(ctx, id, second, []byte("second")))
	requireNoError(t, stageA.WritePart(ctx, id, third, []byte("third")))
	requireNoError(t, stageB.WritePart(ctx, neighbor, first, []byte("neighbor")))
	var parts []io.Reader
	for _, part := range []domain.UploadID{first, second, third} {
		reader, err := stageB.OpenPart(ctx, id, part)
		requireNoError(t, err)
		defer reader.Close()
		parts = append(parts, reader)
	}
	var generation string
	digest, err := b.(spi.KeyedBlobStore).PutWithKey(ctx, io.MultiReader(parts...), func(d spi.BlobDigest) (string, error) {
		generation = d.SHA256 + strings.Repeat("0", 32)
		return generation, nil
	})
	requireNoError(t, err)
	if digest.SizeBytes != 16 {
		t.Fatalf("published size = %d", digest.SizeBytes)
	}
	requireNoError(t, stageA.ClearParts(ctx, id))
	requireNoError(t, stageB.ClearParts(ctx, id))
	for _, part := range []domain.UploadID{first, second, third} {
		if r, err := stageB.OpenPart(ctx, id, part); err == nil {
			r.Close()
			t.Fatalf("staged part %v survived cleanup", part)
		}
	}
	r, err := stageA.OpenPart(ctx, neighbor, first)
	requireNoError(t, err)
	requireNoError(t, r.Close())
	r, err = a.Open(ctx, generation)
	requireNoError(t, err)
	got, err := io.ReadAll(r)
	requireNoError(t, err)
	requireNoError(t, r.Close())
	if string(got) != "firstsecondthird" {
		t.Fatalf("published bytes = %q", got)
	}

	m.mu.Lock()
	m.objects[testPrefix+"/blobs/00/00/"+strings.Repeat("0", 64)] = mockBlob{nil, m.now}
	m.objects[testPrefix+"/blobs/00/00/"+strings.Repeat("1", 96)] = mockBlob{nil, m.now}
	m.objects[testPrefix+"/blobs/22/22/"+strings.Repeat("2", 96)] = mockBlob{nil, m.now.Add(time.Minute)}
	m.objects["another/tenant/blobs/33/33/"+strings.Repeat("3", 96)] = mockBlob{nil, m.now}
	m.mu.Unlock()

	inventory := a.(spi.GenerationObjectInventory)
	cutoff := m.now.Add(time.Second)
	var visited []spi.GenerationObject
	requireNoError(t, inventory.WalkGenerationObjects(ctx, cutoff, func(object spi.GenerationObject) error {
		visited = append(visited, object)
		return nil
	}))
	if want := []spi.GenerationObject{{Key: generation, SizeBytes: 16}}; !slices.Equal(visited, want) {
		t.Fatalf("inventory = %v, want %v", visited, want)
	}
	m.mu.Lock()
	requests := strings.Join(m.requests, "\n")
	m.mu.Unlock()
	if !strings.Contains(requests, "marker=2") || !strings.Contains(requests, "prefix=instance%2Ftenant%2Fblobs%2F") {
		t.Fatalf("inventory did not continue the prefixed listing:\n%s", requests)
	}
	stop := errors.New("stop inventory")
	if err := inventory.WalkGenerationObjects(ctx, cutoff, func(spi.GenerationObject) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("walk callback error = %v", err)
	}
}

func TestAzureStagingAndInventoryHonorCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain an upload so the server can observe the request cancellation.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	b, err := New(testConfig(server.URL + "/arkatest"))
	requireNoError(t, err)
	stage := b.(spi.StagingStore)
	id, part := domain.NewUploadID(), domain.NewUploadID()
	for name, op := range map[string]func(context.Context) error{
		"write": func(ctx context.Context) error { return stage.WritePart(ctx, id, part, []byte("part")) },
		"open": func(ctx context.Context) error {
			r, err := stage.OpenPart(ctx, id, part)
			if r != nil {
				r.Close()
			}
			return err
		},
		"clear": func(ctx context.Context) error { return stage.ClearParts(ctx, id) },
		"walk": func(ctx context.Context) error {
			return b.(spi.GenerationObjectInventory).WalkGenerationObjects(ctx, time.Now(), func(spi.GenerationObject) error {
				return fmt.Errorf("unexpected object")
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if err := op(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("operation error = %v", err)
			}
		})
	}
}

func TestAzureListingsRejectNonAdjacentMarkerCycles(t *testing.T) {
	for _, name := range []string{"generations", "staging"} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			markers := map[string]string{"": "A", "A": "B", "B": "A"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next := markers[r.URL.Query().Get("marker")]
				if requests.Add(1) > int32(len(markers)) {
					next = ""
				}
				w.Header().Set("Content-Type", "application/xml")
				fmt.Fprintf(w, "<EnumerationResults><Blobs/><NextMarker>%s</NextMarker></EnumerationResults>", next)
			}))
			defer server.Close()
			b, err := New(testConfig(server.URL + "/arkatest"))
			requireNoError(t, err)
			switch name {
			case "generations":
				err = b.(spi.GenerationObjectInventory).WalkGenerationObjects(t.Context(), time.Now(), func(spi.GenerationObject) error {
					return errors.New("unexpected generation")
				})
			case "staging":
				err = b.(spi.StagingStore).ClearParts(t.Context(), domain.NewUploadID())
			}
			if err == nil || !strings.Contains(err.Error(), "repeated a continuation marker") || requests.Load() != 3 {
				t.Fatalf("pagination error = %v after %d requests", err, requests.Load())
			}
		})
	}
}

func TestAzureInventorySkipsDirectoriesAndKeepsEmptyBlobs(t *testing.T) {
	emptyKey, directoryKey := strings.Repeat("a", 96), strings.Repeat("b", 96)
	modified := time.Now().UTC().Add(-time.Hour).Format(http.TimeFormat)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<EnumerationResults><Blobs>
			<Blob><Name>%s/blobs/aa/aa/%s</Name><Properties><ResourceType>file</ResourceType><Content-Length>0</Content-Length><Last-Modified>%s</Last-Modified></Properties></Blob>
			<Blob><Name>%s/blobs/bb/bb/%s</Name><Properties><ResourceType>directory</ResourceType><Content-Length>0</Content-Length><Last-Modified>%s</Last-Modified></Properties></Blob>
			</Blobs><NextMarker/></EnumerationResults>`, testPrefix, emptyKey, modified, testPrefix, directoryKey, modified)
	}))
	defer server.Close()
	b, err := New(testConfig(server.URL + "/arkatest"))
	requireNoError(t, err)
	var visited []spi.GenerationObject
	requireNoError(t, b.(spi.GenerationObjectInventory).WalkGenerationObjects(t.Context(), time.Now(), func(object spi.GenerationObject) error {
		visited = append(visited, object)
		return nil
	}))
	if want := []spi.GenerationObject{{Key: emptyKey, SizeBytes: 0}}; !slices.Equal(visited, want) {
		t.Fatalf("inventory = %v, want %v", visited, want)
	}
}

func TestAzureClearPartsOnlyIgnoresContainerNotFound(t *testing.T) {
	for _, tt := range []struct {
		name, code string
		status     int
		wantError  bool
	}{
		{"missing container", "ContainerNotFound", http.StatusNotFound, false},
		{"other 404", "BlobNotFound", http.StatusNotFound, true},
		{"container error with another status", "ContainerNotFound", http.StatusForbidden, true},
		{"authorization failure", "AuthorizationFailure", http.StatusForbidden, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("x-ms-error-code", tt.code)
				w.WriteHeader(tt.status)
			}))
			defer server.Close()
			backend, err := New(testConfig(server.URL + "/arkatest"))
			requireNoError(t, err)
			err = backend.(spi.StagingStore).ClearParts(t.Context(), domain.NewUploadID())
			if (err != nil) != tt.wantError {
				t.Fatalf("clear error = %v, want error = %v", err, tt.wantError)
			}
			err = backend.(spi.GenerationObjectInventory).WalkGenerationObjects(t.Context(), time.Now(), func(spi.GenerationObject) error {
				t.Fatal("unexpected generation from failed listing")
				return nil
			})
			if err == nil {
				t.Fatal("generation inventory swallowed the failed listing")
			}
		})
	}
}
