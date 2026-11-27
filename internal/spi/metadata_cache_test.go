package spi

import (
	"context"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestRevisionCacheBoundsExpiryAndRetry(t *testing.T) {
	var c RevisionCache[int]
	builds := 0
	get := func(key string, size int) (int, error) {
		return c.Get(t.Context(), key, func() (int, int, error) { builds++; return builds, size, nil })
	}
	first, _ := get("one", 20<<20)
	if got, _ := get("one", 20<<20); got != first {
		t.Fatal("missed hot entry")
	}
	get("two", 20<<20)
	if c.entries["one"] != nil {
		t.Fatal("byte bound")
	}
	get("oversize", 33<<20)
	if c.entries["oversize"] != nil {
		t.Fatal("cached oversized entry")
	}
	for i := range 300 {
		get(strconv.Itoa(i), 1)
	}
	if c.lru.Len() != 256 {
		t.Fatal(c.lru.Len())
	}
	e := c.entries["299"]
	v := e.Value.(revisionEntry[int])
	v.expires = time.Now().Add(-time.Minute)
	e.Value = v
	if got, _ := get("299", 1); got == v.value {
		t.Fatal("served expired entry")
	}
	sentinel := errors.New("transient")
	_, err := c.Get(t.Context(), "failure", func() (int, int, error) { return 0, 0, sentinel })
	if err != sentinel || c.entries["failure"] != nil {
		t.Fatal(err)
	}
	if _, err = get("failure", 1); err != nil {
		t.Fatal(err)
	}
}

func TestRevisionCacheWaiterCancellation(t *testing.T) {
	var c RevisionCache[int]
	start, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		c.Get(t.Context(), "revision", func() (int, int, error) { close(start); <-finish; return 1, 1, nil })
	}()
	<-start
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.Get(ctx, "revision", func() (int, int, error) { t.Error("second build"); return 0, 0, nil })
	close(finish)
	<-done
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestStoredValidatorHonorsResponseSizeLimit(t *testing.T) {
	r := httptest.NewRequest("GET", "/index", nil)
	r.Header.Set("If-None-Match", "*")
	w := httptest.NewRecorder()
	var c MetadataFileCache
	err := c.ServeStored(w, r, nil, domain.Repository{}, domain.Asset{SHA256: "digest", SizeBytes: 1025}, "application/xml", 1024)
	if err == nil || w.Code == 304 {
		t.Fatalf("oversize response: %d, %v", w.Code, err)
	}
}
