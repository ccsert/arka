package core

import (
	"io"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestMigrationFallbackChecksumValidation(t *testing.T) {
	for _, key := range []migrationChecksumKey{
		{"sha1", "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{"md5", "900150983cd24fb0d6963f7d28e17f72"},
	} {
		t.Run(key.algorithm, func(t *testing.T) {
			body, err := io.ReadAll(checkedMigrationBody(strings.NewReader("abc"), key))
			if err != nil || string(body) != "abc" {
				t.Fatalf("valid payload: %q, %v", body, err)
			}
			_, err = io.ReadAll(checkedMigrationBody(strings.NewReader("abd"), key))
			if !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
				t.Fatalf("changed payload: expected checksum mismatch, got %v", err)
			}
		})
	}
}

func TestMigrationSizedReaderWithholdsLastChunkOnLengthConflict(t *testing.T) {
	body := &migrationSizedReader{body: strings.NewReader("data extra"), expected: 4, remaining: 4, path: "artifact"}
	buf := make([]byte, 4)
	if n, err := io.ReadFull(body, buf); n != 0 || err == nil || body.blocker == nil || body.blocker.Code != parityByteReadFailed {
		t.Fatalf("partial verification exposed bytes: read=%d err=%v blocker=%+v", n, err, body.blocker)
	}
}
