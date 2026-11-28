package nexus3

import (
	"testing"
	"time"

	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

func TestCursorRejectsOtherQueryUserAndExpiredTokens(t *testing.T) {
	a := New(nil, "test-secret", 1).(*adapter)
	now := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return now }
	key := spi.CatalogCursor{Value: "1.2.3", Repository: "test", ID: uuid.NewString()}
	token := a.encodeCursor(key, "actor\x00path\x00query")
	if got, err := a.decodeCursor(token, "actor\x00path\x00query"); err != nil || got != key {
		t.Fatalf("cursor round trip: %+v %v", got, err)
	}
	for _, binding := range []string{"actor2\x00path\x00query", "actor\x00path\x00query2", "actor\x00path2\x00query"} {
		if _, err := a.decodeCursor(token, binding); err == nil {
			t.Fatalf("cursor replay accepted for %q", binding)
		}
	}
	now = now.Add(15 * time.Minute)
	if _, err := a.decodeCursor(token, "actor\x00path\x00query"); err == nil {
		t.Fatal("expired cursor was accepted")
	}
}
